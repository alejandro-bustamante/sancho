-- name: InsertDownloadJob :one
INSERT INTO download_job (
  id, user_id, source, source_track_id, isrc, quality, status, action,
  max_attempts, batch_id, track_id, finished_at, created_at, updated_at
) VALUES (
  sqlc.arg('id'), sqlc.arg('user_id'), sqlc.arg('source'), sqlc.arg('source_track_id'),
  sqlc.arg('isrc'), sqlc.arg('quality'), sqlc.arg('status'), sqlc.arg('action'),
  sqlc.arg('max_attempts'), sqlc.arg('batch_id'), sqlc.arg('track_id'), sqlc.arg('finished_at'),
  sqlc.arg('created_at'), sqlc.arg('updated_at')
)
RETURNING *;

-- name: GetDownloadJob :one
SELECT * FROM download_job
WHERE id = sqlc.arg('id');

-- name: GetLiveDownloadJob :one
SELECT * FROM download_job
WHERE user_id = sqlc.arg('user_id') AND source = sqlc.arg('source')
  AND source_track_id = sqlc.arg('source_track_id')
  AND status IN ('queued', 'downloading', 'indexing')
LIMIT 1;

-- name: GetUsernameByID :one
SELECT username FROM "user"
WHERE id = sqlc.arg('id');

-- name: ListDownloadJobs :many
SELECT * FROM download_job
WHERE (sqlc.narg('user_id') IS NULL OR user_id = sqlc.narg('user_id'))
  AND (sqlc.narg('status') IS NULL OR status = sqlc.narg('status'))
  AND (sqlc.narg('batch_id') IS NULL OR batch_id = sqlc.narg('batch_id'))
  AND (sqlc.narg('after_created') IS NULL
       OR created_at > sqlc.narg('after_created')
       OR (created_at = sqlc.narg('after_created') AND id > sqlc.narg('after_id')))
ORDER BY created_at, id
LIMIT sqlc.arg('max_rows');

-- name: NextQueuedDownloadJob :one
SELECT * FROM download_job
WHERE status = 'queued' AND (action IN ('link', 'noop') OR source NOT IN (sqlc.slice('paused')))
  AND (retry_at IS NULL OR retry_at <= sqlc.arg('now'))
ORDER BY created_at, id
LIMIT 1;

-- name: NextRetryDownloadJob :one
SELECT * FROM download_job
WHERE status = 'queued' AND retry_at IS NOT NULL AND retry_at > sqlc.arg('now')
ORDER BY retry_at
LIMIT 1;

-- name: StartDownloadJob :execrows
UPDATE download_job
SET status = 'downloading', started_at = sqlc.arg('now'), updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status = 'queued';

-- name: SetDownloadJobStatus :exec
UPDATE download_job
SET status = sqlc.arg('status'), updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status IN ('downloading', 'indexing');

-- name: FinishDownloadJob :exec
UPDATE download_job
SET status = sqlc.arg('status'), attempts = sqlc.arg('attempts'), error_code = sqlc.arg('error_code'),
    error_message = sqlc.arg('error_message'), warning = sqlc.arg('warning'),
    track_id = sqlc.arg('track_id'), finished_at = sqlc.arg('now'), updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status IN ('downloading', 'indexing');

-- name: CancelQueuedDownloadJob :execrows
UPDATE download_job
SET status = 'canceled', finished_at = sqlc.arg('now'), updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status = 'queued';

-- name: RequeueDownloadJob :exec
UPDATE download_job
SET status = 'queued', attempts = sqlc.arg('attempts'), retry_at = sqlc.arg('retry_at'),
    error_code = sqlc.arg('error_code'), error_message = sqlc.arg('error_message'),
    updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status IN ('downloading', 'indexing');

-- name: RetryDownloadJob :one
UPDATE download_job
SET status = 'queued', attempts = 0, retry_at = NULL, error_code = NULL, error_message = NULL,
    warning = NULL, started_at = NULL, finished_at = NULL, updated_at = sqlc.arg('now')
WHERE id = sqlc.arg('id') AND status IN ('failed', 'canceled')
RETURNING *;

-- name: ListInterruptedDownloadJobs :many
SELECT * FROM download_job
WHERE status IN ('downloading', 'indexing');

-- name: CountDownloadJobsByStatus :many
SELECT status, COUNT(*) AS total FROM download_job
GROUP BY status;

-- name: CountQueuedDownloadJobsBySource :many
SELECT source, COUNT(*) AS total FROM download_job
WHERE status = 'queued'
GROUP BY source;

-- name: ListISRCsInLibrary :many
SELECT id, isrc FROM track
WHERE isrc IN (sqlc.slice('isrcs'));

-- name: ListISRCsOwnedByUser :many
SELECT t.isrc FROM user_track ut
JOIN track t ON ut.track_id = t.id
WHERE ut.user_id = sqlc.arg('user_id') AND t.isrc IN (sqlc.slice('isrcs'));

-- name: ListISRCsWithLiveJob :many
SELECT isrc FROM download_job
WHERE user_id = sqlc.arg('user_id') AND status IN ('queued', 'downloading', 'indexing')
  AND isrc IN (sqlc.slice('isrcs'));

-- name: ListUserTracksPage :many
SELECT t.id, t.title, art.name AS artist, alb.title AS album, t.isrc, t.duration,
       t.sample_rate, t.bitrate, t.channels, t.file_size, ut.linked_date
FROM user_track ut
JOIN track t ON ut.track_id = t.id
LEFT JOIN artist art ON t.artist_id = art.id
LEFT JOIN album alb ON t.album_id = alb.id
WHERE ut.user_id = sqlc.arg('user_id') AND t.id > sqlc.arg('after_id')
ORDER BY t.id
LIMIT sqlc.arg('max_rows');
