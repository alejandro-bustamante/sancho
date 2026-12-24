package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
)

const (
	// MaxBatchItems is the most items one POST /downloads accepts.
	MaxBatchItems      = 100
	defaultMaxAttempts = 3
	defaultPageSize    = 50
	maxPageSize        = 200
)

var jobStatuses = map[string]bool{
	"queued": true, "downloading": true, "indexing": true, "success": true, "failed": true, "canceled": true,
}

// QueueItem is one song to download: its id in the source and its ISRC.
type QueueItem struct {
	ID   string
	ISRC string
}

type pauseInfo struct {
	code      apierr.Code
	message   string
	since     time.Time
	nextCheck time.Time
}

type running struct {
	id       string
	cancel   context.CancelFunc
	done     chan struct{}
	canceled bool // by the user, guarded by Queue.mu
}

// Queue is the persistent download queue and its single worker. Jobs live in
// the download_job table; only memory holds which sources are paused and the
// job in progress.
type Queue struct {
	queries  *db.Queries
	rip      *Streamrip
	indexer  *Indexer
	files    *FileManager
	accounts AccountChecker
	red      *redact.Redactor

	// Replaceable in tests.
	Now func() time.Time
	// Backoff is the wait before attempt 2, 3, ... (the last one repeats).
	Backoff []time.Duration
	// PauseRecheck is how often a paused source is checked again.
	PauseRecheck time.Duration
	// StagingRoot holds one folder per job ("" = <SanchoPath>/.staging).
	StagingRoot string
	// CheckInterval spaces the calls of a scan that asks Qobuz for the best
	// quality of each track; CheckLimit caps them per scan.
	CheckInterval time.Duration
	CheckLimit    int

	scan scanState

	mu      sync.Mutex
	paused  map[string]pauseInfo
	current *running
	wakeCh  chan struct{}
}

// NewQueue builds the queue, connects it to rip (the legacy download route
// goes through it) and resumes paused sources when credentials change.
func NewQueue(queries *db.Queries, rip *Streamrip, indexer *Indexer, files *FileManager,
	accounts AccountChecker, creds *CredentialStore, red *redact.Redactor) *Queue {
	q := &Queue{
		queries: queries, rip: rip, indexer: indexer, files: files, accounts: accounts, red: red,
		Now:           time.Now,
		Backoff:       []time.Duration{30 * time.Second, 2 * time.Minute},
		PauseRecheck:  10 * time.Minute,
		CheckInterval: 1500 * time.Millisecond,
		CheckLimit:    MaxAvailableChecks,
		paused:        map[string]pauseInfo{},
		wakeCh:        make(chan struct{}, 1),
	}
	if rip != nil {
		rip.queue = q
	}
	if creds != nil {
		creds.OnChange(q.Resume)
	}
	return q
}

func (q *Queue) wake() {
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

// Resume clears the pause of source and wakes the worker. It never blocks.
func (q *Queue) Resume(source string) {
	q.mu.Lock()
	delete(q.paused, source)
	q.mu.Unlock()
	q.wake()
}

func (q *Queue) stagingRoot() string {
	if q.StagingRoot != "" {
		return q.StagingRoot
	}
	return filepath.Join(config.SanchoPath, ".staging")
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

func ptrStr(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	return &n.String
}

func ptrTime(n sql.NullTime) *time.Time {
	if !n.Valid {
		return nil
	}
	return &n.Time
}

func (q *Queue) username(ctx context.Context, id int64, cache map[int64]string) string {
	if n, ok := cache[id]; ok {
		return n
	}
	n, err := q.queries.GetUsernameByID(ctx, id)
	if err != nil {
		n = ""
	}
	cache[id] = n
	return n
}

func (q *Queue) toJob(ctx context.Context, r db.DownloadJob, cache map[int64]string) model.Job {
	j := model.Job{
		ID: r.ID, User: q.username(ctx, r.UserID, cache), Source: r.Source, SourceTrackID: r.SourceTrackID,
		ISRC: r.Isrc, Quality: int(r.Quality), Status: r.Status, Action: r.Action,
		Attempts: int(r.Attempts), MaxAttempts: int(r.MaxAttempts),
		ErrorCode: ptrStr(r.ErrorCode), ErrorMessage: ptrStr(r.ErrorMessage), Warning: ptrStr(r.Warning),
		BatchID: ptrStr(r.BatchID), CreatedAt: r.CreatedAt, StartedAt: ptrTime(r.StartedAt),
		FinishedAt: ptrTime(r.FinishedAt), UpdatedAt: r.UpdatedAt,
	}
	if r.TrackID.Valid {
		j.TrackID = &r.TrackID.Int64
	}
	return j
}

func isUnique(err error) bool {
	var se sqlite3.Error
	return errors.As(err, &se) && se.Code == sqlite3.ErrConstraint
}

func internal(err error, what string) *apierr.Error {
	log.Printf("queue: %s: %v", what, err)
	return apierr.New(apierr.Internal, "Error interno del servidor.")
}

// capToPlan lowers quality to the maximum of the account, when known.
func (q *Queue) capToPlan(ctx context.Context, source string, quality int) int {
	acc := q.accounts.Get(ctx, source, false)
	if acc.Status == model.AccountOK && acc.MaxQuality != nil && quality > *acc.MaxQuality {
		return *acc.MaxQuality
	}
	return quality
}

// Enqueue adds one job per item and returns the batch id and the jobs. An
// item the user already has gives a finished noop job; one that is in the
// library gives a link job; any other gives a download job. An item that
// already has a live job returns that job.
func (q *Queue) Enqueue(ctx context.Context, user, source string, quality int, items []QueueItem) (string, []model.Job, error) {
	if !config.ValidSource(source) {
		return "", nil, invalid("source debe ser qobuz o deezer.")
	}
	if lo, hi := qualityRange(source); quality < lo || quality > hi {
		return "", nil, invalid(fmt.Sprintf("La calidad debe estar entre %d y %d para %s.", lo, hi, source))
	}
	if len(items) == 0 || len(items) > MaxBatchItems {
		return "", nil, invalid(fmt.Sprintf("items debe tener entre 1 y %d elementos.", MaxBatchItems))
	}
	for _, it := range items {
		if it.ID == "" || it.ISRC == "" || !checkField(it.ID) || !checkField(it.ISRC) {
			return "", nil, invalid("Cada item necesita id e isrc válidos.")
		}
	}
	u, err := q.queries.GetUserByUsername(ctx, user)
	if err == sql.ErrNoRows {
		return "", nil, apierr.New(apierr.UserNotFound, "El usuario no existe.")
	}
	if err != nil {
		return "", nil, internal(err, "user lookup")
	}
	quality = q.capToPlan(ctx, source, quality)

	batch := uuid.New().String()
	cache := map[int64]string{u.ID: u.Username}
	jobs := make([]model.Job, 0, len(items))
	for _, it := range items {
		row, err := q.enqueueOne(ctx, u, source, quality, it, batch)
		if err != nil {
			return "", nil, err
		}
		jobs = append(jobs, q.toJob(ctx, row, cache))
	}
	q.wake()
	return batch, jobs, nil
}

func (q *Queue) enqueueOne(ctx context.Context, u db.User, source string, quality int, it QueueItem, batch string) (db.DownloadJob, error) {
	liveKey := db.GetLiveDownloadJobParams{UserID: u.ID, Source: source, SourceTrackID: it.ID}
	live, err := q.queries.GetLiveDownloadJob(ctx, liveKey)
	if err == nil {
		return live, nil
	}
	if err != sql.ErrNoRows {
		return db.DownloadJob{}, internal(err, "live job lookup")
	}

	isrc := sql.NullString{String: it.ISRC, Valid: true}
	exists, err := q.indexer.IsTrackInLibrary(ctx, it.ISRC)
	if err != nil {
		return db.DownloadJob{}, internal(err, "library lookup")
	}
	now := q.Now().UTC()
	p := db.InsertDownloadJobParams{
		ID: uuid.New().String(), UserID: u.ID, Source: source, SourceTrackID: it.ID, Isrc: it.ISRC,
		Quality: int64(quality), Status: string(model.StatusQueued), Action: model.JobDownload,
		MaxAttempts: defaultMaxAttempts, BatchID: nullStr(batch), CreatedAt: now, UpdatedAt: now,
	}
	if exists {
		track, err := q.queries.SearchTracksByISRC(ctx, isrc)
		if err != nil {
			return db.DownloadJob{}, internal(err, "track lookup")
		}
		linked, err := q.queries.IsTrackLinkedToUserByUsernameAndISRC(ctx, db.IsTrackLinkedToUserByUsernameAndISRCParams{Username: u.Username, Isrc: isrc})
		if err != nil {
			return db.DownloadJob{}, internal(err, "link lookup")
		}
		p.Action = model.JobLink
		if linked == 1 {
			p.Action = model.JobNoop
			p.Status = string(model.StatusSuccess)
			p.TrackID = sql.NullInt64{Int64: track.ID, Valid: true}
			p.FinishedAt = nullTime(now)
		}
	}
	row, err := q.queries.InsertDownloadJob(ctx, p)
	if isUnique(err) { // another request created the same live job meanwhile
		if live, err2 := q.queries.GetLiveDownloadJob(ctx, liveKey); err2 == nil {
			return live, nil
		}
	}
	if err != nil {
		return db.DownloadJob{}, internal(err, "insert job")
	}
	return row, nil
}

// GetJob returns one job.
func (q *Queue) GetJob(ctx context.Context, id string) (model.Job, error) {
	r, err := q.queries.GetDownloadJob(ctx, id)
	if err == sql.ErrNoRows {
		return model.Job{}, apierr.New(apierr.NotFound, "Trabajo no encontrado.")
	}
	if err != nil {
		return model.Job{}, internal(err, "get job")
	}
	return q.toJob(ctx, r, map[int64]string{}), nil
}

// JobFilter selects jobs in ListJobs. Empty fields do not filter.
type JobFilter struct {
	User    string
	Status  string
	BatchID string
	Limit   int // 0 = default
	Cursor  string
}

// ListJobs returns a page of jobs by (created_at, id), oldest first, and the
// cursor of the next page ("" when there is none).
func (q *Queue) ListJobs(ctx context.Context, f JobFilter) ([]model.Job, string, error) {
	p := db.ListDownloadJobsParams{}
	if f.Limit == 0 {
		f.Limit = defaultPageSize
	}
	if f.Limit < 0 || f.Limit > maxPageSize {
		return nil, "", invalid(fmt.Sprintf("limit debe estar entre 1 y %d.", maxPageSize))
	}
	if f.User != "" {
		u, err := q.queries.GetUserByUsername(ctx, f.User)
		if err == sql.ErrNoRows {
			return nil, "", apierr.New(apierr.UserNotFound, "El usuario no existe.")
		}
		if err != nil {
			return nil, "", internal(err, "user lookup")
		}
		p.UserID = u.ID
	}
	if f.Status != "" {
		if !jobStatuses[f.Status] {
			return nil, "", invalid("status no es válido.")
		}
		p.Status = f.Status
	}
	if f.BatchID != "" {
		p.BatchID = f.BatchID
	}
	if f.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		at, id, ok := strings.Cut(string(raw), "|")
		t, terr := time.Parse(time.RFC3339Nano, at)
		if err != nil || !ok || terr != nil || id == "" {
			return nil, "", invalid("cursor no es válido.")
		}
		p.AfterCreated = t.UTC()
		p.AfterID = nullStr(id)
	}
	p.MaxRows = int64(f.Limit) + 1
	rows, err := q.queries.ListDownloadJobs(ctx, p)
	if err != nil {
		return nil, "", internal(err, "list jobs")
	}
	next := ""
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
		last := rows[len(rows)-1]
		next = base64.RawURLEncoding.EncodeToString([]byte(last.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID))
	}
	cache := map[int64]string{}
	jobs := make([]model.Job, 0, len(rows))
	for _, r := range rows {
		jobs = append(jobs, q.toJob(ctx, r, cache))
	}
	return jobs, next, nil
}

// RetryJob puts a failed or canceled job back in the queue with no attempts.
func (q *Queue) RetryJob(ctx context.Context, id string) (model.Job, error) {
	r, err := q.queries.RetryDownloadJob(ctx, db.RetryDownloadJobParams{ID: id, Now: q.Now().UTC()})
	if err == sql.ErrNoRows {
		if _, err := q.GetJob(ctx, id); err != nil {
			return model.Job{}, err
		}
		return model.Job{}, apierr.New(apierr.Conflict, "Solo se pueden reintentar trabajos fallidos o cancelados.")
	}
	if isUnique(err) {
		return model.Job{}, apierr.New(apierr.Conflict, "Ya hay un trabajo en curso para esta canción.")
	}
	if err != nil {
		return model.Job{}, internal(err, "retry job")
	}
	q.wake()
	return q.toJob(ctx, r, map[int64]string{}), nil
}

// CancelJob cancels a live job. A job in progress is stopped (rip is killed
// and its files removed); the call returns once the worker is done with it.
func (q *Queue) CancelJob(ctx context.Context, id string) (model.Job, error) {
	for attempt := 0; ; attempt++ {
		job, err := q.GetJob(ctx, id)
		if err != nil {
			return model.Job{}, err
		}
		if job.Status != "queued" || attempt >= 3 {
			return q.cancelStarted(ctx, job)
		}
		// Applies only while the job has not been started.
		n, err := q.queries.CancelQueuedDownloadJob(ctx, db.CancelQueuedDownloadJobParams{ID: id, Now: nullTime(q.Now().UTC())})
		if err != nil {
			return model.Job{}, internal(err, "cancel job")
		}
		if n > 0 {
			return q.GetJob(ctx, id)
		}
		// The worker took it first: look again.
	}
}

func (q *Queue) cancelStarted(ctx context.Context, job model.Job) (model.Job, error) {
	id := job.ID
	switch job.Status {
	case "downloading", "indexing":
		q.mu.Lock()
		cur := q.current
		if cur != nil && cur.id == id {
			cur.canceled = true
			cur.cancel()
		} else {
			cur = nil
		}
		q.mu.Unlock()
		if cur != nil {
			select {
			case <-cur.done:
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
		} else { // marked as live but nobody runs it
			_ = q.queries.FinishDownloadJob(ctx, db.FinishDownloadJobParams{ID: id, Status: "canceled", Attempts: int64(job.Attempts), Now: nullTime(q.Now().UTC())})
		}
	default:
		return model.Job{}, apierr.New(apierr.Conflict, "El trabajo no se puede cancelar: ya terminó.")
	}
	return q.GetJob(ctx, id)
}

// State describes the queue: paused sources and why, the job in progress and
// how many jobs wait.
func (q *Queue) State(ctx context.Context) (model.QueueState, error) {
	counts, err := q.queries.CountQueuedDownloadJobsBySource(ctx)
	if err != nil {
		return model.QueueState{}, internal(err, "count queue")
	}
	bySource := map[string]int64{}
	var total int64
	for _, c := range counts {
		bySource[c.Source] = c.Total
		total += c.Total
	}
	st := model.QueueState{Queued: total, Sources: []model.SourceQueue{}}
	q.mu.Lock()
	for _, s := range sources {
		sq := model.SourceQueue{Source: s, Queued: bySource[s]}
		if p, ok := q.paused[s]; ok {
			code, msg, since := string(p.code), p.message, p.since
			sq.Paused, sq.Reason, sq.Message, sq.Since = true, &code, &msg, &since
		}
		st.Sources = append(st.Sources, sq)
	}
	cur := q.current
	q.mu.Unlock()
	if cur != nil {
		if j, err := q.GetJob(ctx, cur.id); err == nil {
			st.Current = &j
		}
	}
	return st, nil
}
