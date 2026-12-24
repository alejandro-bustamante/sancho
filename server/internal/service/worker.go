package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

const idleWait = time.Hour

// jobResult is what one attempt of a job produced.
type jobResult struct {
	trackID int64
	quality int64
	warning string
	err     *apierr.Error // nil = success
}

func isAccountCode(c apierr.Code) bool {
	return c == apierr.NoSubscription || c == apierr.LoginFailed || c == apierr.BadAppCredentials
}

// retriable reports whether a failure may pass by itself. The other ones are
// about the song (not available, quality not allowed, no ISRC...).
func retriable(c apierr.Code) bool {
	return c == apierr.Timeout || c == apierr.Unavailable || c == apierr.Internal
}

func (q *Queue) backoff(attempts int) time.Duration {
	if len(q.Backoff) == 0 {
		return 0
	}
	i := attempts - 1
	if i < 0 {
		i = 0
	}
	if i >= len(q.Backoff) {
		i = len(q.Backoff) - 1
	}
	return q.Backoff[i]
}

// Recover runs once at startup, before the worker: jobs left in progress go
// back to the queue spending an attempt (or fail after max attempts) and the
// half-downloaded files of rip are removed.
func (q *Queue) Recover() {
	bg := context.Background()
	// An upgrade cut short is repaired before anything else touches the files.
	q.files.RecoverSwaps()
	jobs, err := q.queries.ListInterruptedDownloadJobs(bg)
	if err != nil {
		log.Printf("queue: could not list interrupted jobs: %v", err)
	}
	now := q.Now().UTC()
	msg := "El servidor se reinició durante la descarga."
	for _, j := range jobs {
		attempts := j.Attempts + 1
		if attempts > j.MaxAttempts {
			err = q.queries.FinishDownloadJob(bg, db.FinishDownloadJobParams{
				ID: j.ID, Status: "failed", Attempts: attempts, ErrorCode: nullStr(string(apierr.Interrupted)),
				ErrorMessage: nullStr(msg), Now: nullTime(now),
			})
			q.historyIf(j, 0, "failed", string(apierr.Interrupted)+": "+msg)
		} else {
			err = q.queries.RequeueDownloadJob(bg, db.RequeueDownloadJobParams{
				ID: j.ID, Attempts: attempts, ErrorCode: nullStr(string(apierr.Interrupted)),
				ErrorMessage: nullStr(msg), Now: now,
			})
		}
		if err != nil {
			log.Printf("queue: could not recover job %s: %v", j.ID, err)
		}
	}
	if err := os.RemoveAll(q.stagingRoot()); err != nil {
		log.Printf("queue: could not clean the staging folder: %v", err)
	}
	if len(jobs) > 0 {
		log.Printf("queue: %d interrupted job(s) recovered", len(jobs))
	}
}

// Run recovers and then works until ctx ends. One job at a time. The job in
// progress when ctx ends goes back to the queue without spending an attempt.
func (q *Queue) Run(ctx context.Context) {
	q.Recover()
	for ctx.Err() == nil {
		job, wait := q.next()
		if job == nil {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-q.wakeCh:
				t.Stop()
			case <-t.C:
				q.recheckPaused(ctx)
			}
			continue
		}
		q.process(ctx, *job)
	}
}

// next returns the oldest runnable job. Without one it returns how long to
// wait: until a backoff ends or a paused source is checked again.
func (q *Queue) next() (*db.DownloadJob, time.Duration) {
	bg := context.Background()
	now := q.Now().UTC()
	q.mu.Lock()
	skip := []string{""} // an empty list would make NOT IN match nothing
	wait := idleWait
	for s, p := range q.paused {
		skip = append(skip, s)
		if d := p.nextCheck.Sub(now); d < wait {
			wait = d
		}
	}
	q.mu.Unlock()
	j, err := q.queries.NextQueuedDownloadJob(bg, db.NextQueuedDownloadJobParams{Paused: skip, Now: nullTime(now)})
	if err == nil {
		return &j, 0
	}
	if err != sql.ErrNoRows {
		log.Printf("queue: could not read the queue: %v", err)
		return nil, 5 * time.Second
	}
	if r, err := q.queries.NextRetryDownloadJob(bg, nullTime(now)); err == nil && r.RetryAt.Valid {
		if d := r.RetryAt.Time.Sub(now); d < wait {
			wait = d
		}
	}
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	return nil, wait
}

// recheckPaused asks the accounts of the paused sources again.
func (q *Queue) recheckPaused(ctx context.Context) {
	now := q.Now().UTC()
	q.mu.Lock()
	var due []string
	for s, p := range q.paused {
		if !p.nextCheck.After(now) {
			due = append(due, s)
		}
	}
	q.mu.Unlock()
	for _, s := range due {
		acc := q.accounts.Get(ctx, s, true)
		q.mu.Lock()
		if p, ok := q.paused[s]; ok {
			if acc.CanDownload {
				delete(q.paused, s)
			} else {
				p.nextCheck = now.Add(q.PauseRecheck)
				q.paused[s] = p
			}
		}
		q.mu.Unlock()
	}
}

func (q *Queue) pause(source string, e *apierr.Error) {
	now := q.Now().UTC()
	q.mu.Lock()
	defer q.mu.Unlock()
	if p, ok := q.paused[source]; ok {
		p.code, p.message = e.Code, e.Message
		q.paused[source] = p
		return
	}
	q.paused[source] = pauseInfo{code: e.Code, message: e.Message, since: now, nextCheck: now.Add(q.PauseRecheck)}
	log.Printf("queue: %s paused (%s)", source, e.Code)
}

func (q *Queue) process(ctx context.Context, job db.DownloadJob) {
	bg := context.Background()
	now := q.Now().UTC()
	n, err := q.queries.StartDownloadJob(bg, db.StartDownloadJobParams{ID: job.ID, Now: nullTime(now)})
	if err != nil {
		log.Printf("queue: could not start job %s: %v", job.ID, err)
		time.Sleep(time.Second)
		return
	}
	if n == 0 { // canceled meanwhile
		return
	}
	jctx, cancel := context.WithCancel(ctx)
	run := &running{id: job.ID, cancel: cancel, done: make(chan struct{})}
	q.mu.Lock()
	q.current = run
	q.mu.Unlock()
	defer func() {
		cancel()
		q.mu.Lock()
		q.current = nil
		q.mu.Unlock()
		close(run.done)
	}()

	res := q.execute(jctx, job)

	q.mu.Lock()
	userCanceled := run.canceled
	q.mu.Unlock()
	now = q.Now().UTC()
	switch e := res.err; {
	case e == nil:
		q.finish(job, "success", nil, res)
	case userCanceled:
		q.finish(job, "canceled", nil, jobResult{})
	case ctx.Err() != nil: // shutting down: resume on the next start, no attempt spent
		q.requeue(job, job.Attempts, time.Time{}, nil)
	case isAccountCode(e.Code): // not the song's fault: wait for the account
		q.requeue(job, job.Attempts, time.Time{}, nil)
		q.pause(job.Source, e)
	case retriable(e.Code) && job.Attempts+1 < job.MaxAttempts:
		attempts := job.Attempts + 1
		q.requeue(job, attempts, now.Add(q.backoff(int(attempts))), e)
	default:
		q.finish(job, "failed", e, res)
	}
}

func (q *Queue) requeue(job db.DownloadJob, attempts int64, retryAt time.Time, e *apierr.Error) {
	p := db.RequeueDownloadJobParams{ID: job.ID, Attempts: attempts, Now: q.Now().UTC()}
	if !retryAt.IsZero() {
		p.RetryAt = nullTime(retryAt.UTC())
	}
	if e != nil {
		p.ErrorCode, p.ErrorMessage = nullStr(string(e.Code)), nullStr(q.red.Text(e.Message))
	}
	if err := q.queries.RequeueDownloadJob(context.Background(), p); err != nil {
		log.Printf("queue: could not requeue job %s: %v", job.ID, err)
	}
}

// finish stores the end of a job and its history row.
func (q *Queue) finish(job db.DownloadJob, status string, e *apierr.Error, res jobResult) {
	p := db.FinishDownloadJobParams{ID: job.ID, Status: status, Attempts: job.Attempts, Warning: nullStr(res.warning), Now: nullTime(q.Now().UTC())}
	if status == "failed" { // the failed try counts
		p.Attempts++
	}
	if res.trackID > 0 {
		p.TrackID = sql.NullInt64{Int64: res.trackID, Valid: true}
	}
	histErr := ""
	if e != nil {
		msg := q.red.Text(e.Message)
		p.ErrorCode, p.ErrorMessage = nullStr(string(e.Code)), nullStr(msg)
		histErr = string(e.Code) + ": " + msg
	}
	// The history goes first: whoever sees the job finished finds its row.
	if status == "success" || status == "failed" {
		quality := res.quality
		if quality == 0 {
			quality = job.Quality
		}
		q.historyAt(job, res.trackID, status, histErr, quality)
	}
	if err := q.queries.FinishDownloadJob(context.Background(), p); err != nil {
		log.Printf("queue: could not finish job %s: %v", job.ID, err)
	}
}

func (q *Queue) historyIf(job db.DownloadJob, trackID int64, status, errMsg string) {
	q.historyAt(job, trackID, status, errMsg, job.Quality)
}

// historyAt writes the legacy download_history row of a finished job (its id
// is the job id). The table only knows qualities 0 to 3.
func (q *Queue) historyAt(job db.DownloadJob, trackID int64, status, errMsg string, quality int64) {
	user := q.username(context.Background(), job.UserID, map[int64]string{})
	if user == "" || q.rip == nil {
		return
	}
	q.rip.saveDownloadHistory(context.Background(), job.ID, user, job.Source, trackID, quality, status, errMsg)
}

// execute runs one attempt of a job.
func (q *Queue) execute(ctx context.Context, job db.DownloadJob) jobResult {
	bg := context.Background()
	user := q.username(bg, job.UserID, map[int64]string{})
	if user == "" {
		return jobResult{err: apierr.New(apierr.UserNotFound, "El usuario ya no existe.")}
	}
	if job.Action == model.JobNoop {
		return jobResult{}
	}

	if job.Action == model.JobUpgrade {
		return q.upgrade(ctx, job)
	}

	// The song may be in the library by now (another job, or an old link job).
	track, err := q.queries.SearchTracksByISRC(bg, sql.NullString{String: job.Isrc, Valid: true})
	if err == nil {
		if _, err := q.files.LinkExistingTrack(bg, track.ID, user); err != nil {
			return jobResult{err: internal(err, "link job "+job.ID)}
		}
		q.noteQuality(track.ID, false, int(job.Quality), "", "")
		return jobResult{trackID: track.ID}
	}
	if err != sql.ErrNoRows {
		return jobResult{err: internal(err, "track lookup")}
	}
	return q.download(ctx, job, user)
}

// prepare checks the account of a source before rip runs and lowers the
// quality to what the plan allows.
func (q *Queue) prepare(ctx context.Context, source string, quality int) (int, *apierr.Error) {
	effective := quality
	acc := q.accounts.Get(ctx, source, false)
	switch acc.Status {
	case model.AccountOK:
		if acc.MaxQuality != nil && effective > *acc.MaxQuality {
			effective = *acc.MaxQuality
		}
	case string(apierr.NoSubscription), string(apierr.LoginFailed), string(apierr.BadAppCredentials):
		return 0, accountError(acc)
	}
	if c, ok := q.rip.runner.(interface{ Check() error }); ok {
		if err := c.Check(); err != nil {
			return 0, apierr.As(err)
		}
	}
	return effective, nil
}

// ripTo downloads a track of the source into folder (created here) and
// returns the path of the file rip reports.
func (q *Queue) ripTo(ctx context.Context, source, sourceTrackID string, effective int, folder string) (string, *apierr.Error) {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", internal(err, "staging folder")
	}
	args := []string{"--quality", strconv.Itoa(effective), "--no-db", "--folder", folder, "id", source, "track", sourceTrackID}
	log.Printf("Executing rip: %v", args)

	res, err := q.rip.run(ctx, q.rip.downloadTimeout, args...)
	if err != nil {
		if ctx.Err() != nil {
			return "", apierr.New(apierr.Internal, "Descarga cancelada.")
		}
		return "", apierr.As(err)
	}
	if res.ExitCode != 0 {
		return "", q.rip.ripFailure(source, res, "rip terminó con error.")
	}
	// rip can exit 0 without the JSON block when the track is not available;
	// the output then explains why. The path is read from the raw output:
	// redaction could alter it.
	path, err := extractDownloadPath(res.Stdout)
	if err != nil {
		return "", q.rip.ripFailure(source, res, "rip no devolvió el archivo descargado.")
	}
	if ctx.Err() != nil {
		return "", apierr.New(apierr.Internal, "Descarga cancelada.")
	}
	return path, nil
}

func (q *Queue) download(ctx context.Context, job db.DownloadJob, user string) jobResult {
	bg := context.Background()
	source := job.Source

	effective, aerr := q.prepare(ctx, source, int(job.Quality))
	if aerr != nil {
		return jobResult{err: aerr}
	}

	// Every job downloads into a folder of its own, removed in any case.
	staging := filepath.Join(q.stagingRoot(), job.ID)
	defer os.RemoveAll(staging)
	path, aerr := q.ripTo(ctx, source, job.SourceTrackID, effective, staging)
	if aerr != nil {
		return jobResult{err: aerr}
	}

	_ = q.queries.SetDownloadJobStatus(bg, db.SetDownloadJobStatusParams{ID: job.ID, Status: "indexing", Now: q.Now().UTC()})
	out := jobResult{quality: int64(effective)}
	info, err := os.Stat(path)
	if err != nil {
		out.err = apierr.New(apierr.Internal, fmt.Sprintf("file not found: %v", err))
		return out
	}
	fileISRC, err := q.indexer.FileISRC(path)
	if err != nil {
		out.err = apierr.New(apierr.Internal, q.red.Text(err.Error()))
		return out
	}
	if fileISRC == "" {
		out.err = apierr.New(apierr.ISRCNotFound, "El archivo descargado no tiene ISRC.")
		return out
	}
	// The file's ISRC is the one indexed; a different one is only a warning.
	if !strings.EqualFold(fileISRC, job.Isrc) {
		out.warning = "isrc_mismatch"
	}

	trackID, err := q.indexer.IndexFile(bg, info, path, user)
	var exists *TrackExistsError
	fresh := false
	switch {
	case errors.As(err, &exists):
		// Already in the library under that ISRC: drop the download, link that one.
		os.Remove(path)
		trackID = exists.TrackID
	case err != nil:
		out.err = apierr.New(apierr.Internal, q.red.Text(fmt.Sprintf("indexing error: %v", err)))
		return out
	default:
		if _, err := q.files.PlaceNewTrack(bg, trackID); err != nil {
			_ = q.queries.DeleteTrack(bg, trackID) // do not leave a row pointing to the staging folder
			out.err = apierr.New(apierr.Internal, q.red.Text(err.Error()))
			return out
		}
		fresh = true
	}
	if _, err := q.files.LinkExistingTrack(bg, trackID, user); err != nil {
		out.err = apierr.New(apierr.Internal, q.red.Text(fmt.Sprintf("symlink error: %v", err)))
		return out
	}
	q.noteQuality(trackID, fresh, effective, source, job.SourceTrackID)
	out.trackID = trackID
	return out
}
