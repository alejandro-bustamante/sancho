package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/google/uuid"
)

const (
	// MaxUpgradeBatch is the most tracks one POST /upgrades queues.
	MaxUpgradeBatch = 100
	// durationTolerance is how much the duration of the new file may differ.
	durationTolerance = 2 * time.Second
	// upgradeKeyPrefix fills source_track_id of an upgrade job until the id in
	// the source is resolved; it keeps the "one live job" index per track.
	upgradeKeyPrefix = "track:"
)

// UpgradeRequest asks for better files. Give TrackIDs or QualityStatus.
type UpgradeRequest struct {
	TrackIDs      []int64
	QualityStatus string
	Source        string // required: the caller applies the default source
	Quality       *int   // default: the best the source has
}

// UpgradeTracks queues one upgrade job per track. A track that already has a
// live upgrade job returns that job. Tracks that cannot be upgraded are listed
// in Skipped with the reason.
func (q *Queue) UpgradeTracks(ctx context.Context, req UpgradeRequest) (model.UpgradeResult, error) {
	res := model.UpgradeResult{Jobs: []model.Job{}, Skipped: []model.UpgradeSkip{}}
	if !config.ValidSource(req.Source) {
		return res, invalid("source debe ser qobuz o deezer.")
	}
	lo, hi := qualityRange(req.Source)
	quality := hi
	if req.Quality != nil {
		quality = *req.Quality
	}
	if quality < lo || quality > hi {
		return res, invalid(fmt.Sprintf("La calidad debe estar entre %d y %d para %s.", lo, hi, req.Source))
	}

	var ids []int64
	switch {
	case len(req.TrackIDs) > 0 && req.QualityStatus != "":
		return res, invalid("Indica track_ids o quality_status, no los dos.")
	case len(req.TrackIDs) > 0:
		if len(req.TrackIDs) > MaxUpgradeBatch {
			return res, invalid(fmt.Sprintf("track_ids admite hasta %d elementos.", MaxUpgradeBatch))
		}
		seen := map[int64]bool{}
		for _, id := range req.TrackIDs {
			if id <= 0 {
				return res, invalid("Cada id de track_ids debe ser un entero positivo.")
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	case req.QualityStatus != "":
		if !qualityStatuses[req.QualityStatus] {
			return res, invalid("quality_status debe ser ok, below, max_available o unknown.")
		}
		n, err := q.queries.CountTracksByQualityStatus(ctx, req.QualityStatus)
		if err != nil {
			return res, internal(err, "count tracks")
		}
		res.Matched = &n
		ids, err = q.queries.ListTrackIDsByQualityStatus(ctx, db.ListTrackIDsByQualityStatusParams{
			Status: req.QualityStatus, MaxRows: MaxUpgradeBatch})
		if err != nil {
			return res, internal(err, "list tracks")
		}
	default:
		return res, invalid("Falta track_ids o quality_status.")
	}
	quality = q.capToPlan(ctx, req.Source, quality)

	res.BatchID = uuid.New().String()
	cache := map[int64]string{}
	for _, id := range ids {
		row, skip, err := q.enqueueUpgrade(ctx, id, req.Source, quality, res.BatchID)
		if err != nil {
			return res, err
		}
		if skip != "" {
			res.Skipped = append(res.Skipped, model.UpgradeSkip{TrackID: id, Reason: skip})
			continue
		}
		res.Jobs = append(res.Jobs, q.toJob(ctx, row, cache))
	}
	if len(res.Jobs) > 0 {
		q.wake()
	}
	return res, nil
}

// UpgradeTrack queues the upgrade of one track and returns its job.
func (q *Queue) UpgradeTrack(ctx context.Context, trackID int64, source string, quality *int) (model.Job, error) {
	res, err := q.UpgradeTracks(ctx, UpgradeRequest{TrackIDs: []int64{trackID}, Source: source, Quality: quality})
	if err != nil {
		return model.Job{}, err
	}
	if len(res.Jobs) > 0 {
		return res.Jobs[0], nil
	}
	switch res.Skipped[0].Reason {
	case "not_found":
		return model.Job{}, apierr.New(apierr.NotFound, "Canción no encontrada.")
	case "no_isrc":
		return model.Job{}, apierr.New(apierr.ISRCNotFound, "La canción no tiene ISRC.")
	case "no_owner":
		return model.Job{}, apierr.New(apierr.Conflict, "Ningún usuario tiene esta canción.")
	default:
		return model.Job{}, apierr.New(apierr.Conflict, "La canción ya tiene la mejor calidad disponible.")
	}
}

// enqueueUpgrade adds the job of one track. skip is the reason when the track
// cannot be upgraded. The job belongs to the first user that has the track.
func (q *Queue) enqueueUpgrade(ctx context.Context, trackID int64, source string, quality int, batch string) (db.DownloadJob, string, error) {
	track, err := q.queries.GetTrackByID(ctx, trackID)
	if err == sql.ErrNoRows {
		return db.DownloadJob{}, "not_found", nil
	}
	if err != nil {
		return db.DownloadJob{}, "", internal(err, "track lookup")
	}
	trackKey := sql.NullInt64{Int64: trackID, Valid: true}
	live, err := q.queries.GetLiveUpgradeJobForTrack(ctx, trackKey)
	if err == nil {
		return live, "", nil
	}
	if err != sql.ErrNoRows {
		return db.DownloadJob{}, "", internal(err, "live job lookup")
	}
	if !track.Isrc.Valid || track.Isrc.String == "" {
		return db.DownloadJob{}, "no_isrc", nil
	}
	if row, err := q.queries.GetTrackQuality(ctx, trackID); err == nil && row.Status == QualityMaxAvailable {
		return db.DownloadJob{}, "max_available", nil
	}
	owners, err := q.queries.ListTrackOwners(ctx, trackKey)
	if err != nil {
		return db.DownloadJob{}, "", internal(err, "track owners")
	}
	if len(owners) == 0 {
		return db.DownloadJob{}, "no_owner", nil
	}
	now := q.Now().UTC()
	row, err := q.queries.InsertDownloadJob(ctx, db.InsertDownloadJobParams{
		ID: uuid.New().String(), UserID: owners[0].UserID.Int64, Source: source,
		SourceTrackID: upgradeKeyPrefix + fmt.Sprint(trackID), Isrc: track.Isrc.String,
		Quality: int64(quality), Status: string(model.StatusQueued), Action: model.JobUpgrade,
		MaxAttempts: defaultMaxAttempts, BatchID: nullStr(batch), TrackID: trackKey, CreatedAt: now, UpdatedAt: now,
	})
	if isUnique(err) { // another request queued it meanwhile
		if live, err2 := q.queries.GetLiveUpgradeJobForTrack(ctx, trackKey); err2 == nil {
			return live, "", nil
		}
	}
	if err != nil {
		return db.DownloadJob{}, "", internal(err, "insert upgrade job")
	}
	return row, "", nil
}

func levelPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// upgrade runs one upgrade job: it looks for a better file in the source and,
// only when every check passes, swaps it for the current one. Whatever
// happens before the swap leaves the current file untouched.
func (q *Queue) upgrade(ctx context.Context, job db.DownloadJob) jobResult {
	bg := context.Background()
	if !job.TrackID.Valid {
		return jobResult{err: apierr.New(apierr.Internal, "El trabajo de mejora no indica la canción.")}
	}
	track, err := q.queries.GetTrackByID(bg, job.TrackID.Int64)
	if err == sql.ErrNoRows {
		return jobResult{err: apierr.New(apierr.NotFound, "La canción ya no existe.")}
	}
	if err != nil {
		return jobResult{err: internal(err, "track lookup")}
	}
	if !track.Isrc.Valid || track.Isrc.String == "" {
		return jobResult{err: apierr.New(apierr.ISRCNotFound, "La canción no tiene ISRC.")}
	}
	cur, why := fileQualityOrError(track.FilePath)
	if why == "file_missing" {
		return jobResult{err: apierr.New(apierr.FileMissing, "El archivo actual no existe.")}
	}
	if why != "" {
		return jobResult{err: apierr.New(apierr.FileMissing, "El archivo actual no se puede leer.")}
	}
	// Make sure there is a row to keep the source ids and the maximum in.
	q.noteQuality(track.ID, false, int(job.Quality), "", "")
	row, rowErr := q.queries.GetTrackQuality(bg, track.ID)
	var old *db.TrackQuality
	if rowErr == nil {
		old = &row
	}

	// The account first: a source that cannot be used pauses the queue
	// before rip is asked anything. The quality is capped to the plan here.
	source := job.Source
	effective, aerr := q.prepare(ctx, source, int(job.Quality))
	if aerr != nil {
		return jobResult{err: aerr}
	}

	// Id of the song in the source, and the best the source offers.
	max := (*int)(nil)
	if old != nil {
		max = levelPtr(old.MaxAvailableLevel)
	}
	sourceID := ""
	if old != nil && old.Source.String == source {
		sourceID = old.SourceTrackID.String
	}
	if sourceID == "" {
		id, found, err := q.searchSource(ctx, source, track.Isrc.String)
		if err != nil {
			return jobResult{err: apierr.As(err)}
		}
		sourceID = id
		if found != nil {
			max = found
		}
		if old != nil {
			_ = q.queries.SetTrackQualitySource(bg, db.SetTrackQualitySourceParams{
				TrackID: track.ID, Source: nullStr(source), SourceTrackID: nullStr(sourceID)})
			if found != nil {
				_ = q.setMaxAvailable(bg, track.ID, found)
			}
		}
	}

	// What can be asked: no more than the plan and the source allow.
	if max != nil && effective > *max {
		effective = *max
	}
	if effective <= cur.Level {
		return jobResult{err: apierr.New(apierr.NotBetter, fmt.Sprintf(
			"No hay una calidad mejor que el nivel %d con esta cuenta y fuente.", cur.Level))}
	}

	staging := filepath.Join(q.stagingRoot(), job.ID)
	defer os.RemoveAll(staging)
	path, aerr := q.ripTo(ctx, source, sourceID, effective, staging)
	if aerr != nil {
		return jobResult{err: aerr}
	}
	_ = q.queries.SetDownloadJobStatus(bg, db.SetDownloadJobStatusParams{ID: job.ID, Status: "indexing", Now: q.Now().UTC()})

	// Checks. The current file is not touched until all of them pass.
	info, err := os.Stat(path)
	if err != nil {
		return jobResult{err: apierr.New(apierr.Internal, "El archivo descargado no existe.")}
	}
	fresh, why := fileQualityOrError(path)
	if why != "" {
		return jobResult{err: apierr.New(apierr.Internal, "El archivo descargado no se puede leer.")}
	}
	isrc, err := q.indexer.FileISRC(path)
	if err != nil {
		return jobResult{err: apierr.New(apierr.Internal, "El archivo descargado no se puede leer.")}
	}
	if !strings.EqualFold(isrc, track.Isrc.String) {
		return jobResult{err: apierr.New(apierr.ISRCMismatch, "El archivo descargado tiene otro ISRC; se deja el actual.")}
	}
	curDur := cur.Duration
	if curDur <= 0 && track.Duration.Valid {
		curDur = time.Duration(track.Duration.Int64) * time.Millisecond
	}
	if curDur <= 0 || fresh.Duration <= 0 {
		return jobResult{err: apierr.New(apierr.DurationMismatch, "No se pudo comprobar la duración; se deja el archivo actual.")}
	}
	if d := fresh.Duration - curDur; d > durationTolerance || -d > durationTolerance {
		return jobResult{err: apierr.New(apierr.DurationMismatch, "La duración del archivo descargado difiere en más de 2 segundos; se deja el actual.")}
	}
	if fresh.Level <= cur.Level {
		return jobResult{err: apierr.New(apierr.NotBetter, fmt.Sprintf(
			"El archivo descargado (nivel %d) no mejora el actual (nivel %d).", fresh.Level, cur.Level))}
	}

	// The swap. The quality row is stored in the same transaction.
	if r, err := q.queries.GetTrackQuality(bg, track.ID); err == nil {
		old = &r // the look-ups above may have stored the maximum
	}
	params := qualityParams(track.ID, fresh, "", effective, source, sourceID, old, q.Now())
	err = q.files.SwapTrackFile(bg, SwapParams{
		TrackID: track.ID, NewPath: path, New: fresh, NewSize: info.Size(), Quality: params,
	})
	if err != nil {
		return jobResult{err: internal(err, "swap track "+fmt.Sprint(track.ID))}
	}
	return jobResult{trackID: track.ID, quality: int64(fresh.Level)}
}
