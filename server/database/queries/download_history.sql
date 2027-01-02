-- name: InsertDownloadHistory :one
INSERT INTO download_history (
  id, user_id, track_id, quality, 
  status, service, completed_at, error_message
) VALUES (
  sqlc.arg('id'), sqlc.arg('user_id'), sqlc.arg('track_id'),
  sqlc.arg('quality'), sqlc.arg('status'), sqlc.arg('service'), 
  sqlc.arg('completed_at'), sqlc.arg('error_message')
)
RETURNING *;

-- name: UpdateDownloadCompletion :exec
UPDATE download_history
SET completed_at = CURRENT_TIMESTAMP, status = sqlc.arg('status'), error_message = sqlc.arg('error_message')
WHERE id = sqlc.arg('id');

-- name: ListDownloadHistory :many
SELECT
  sqlc.embed(download_history),
  CAST(COALESCE(u.username, '') AS TEXT) AS username,
  CAST(COALESCE(t.title, '') AS TEXT) AS title
FROM download_history
LEFT JOIN "user" AS u ON download_history.user_id = u.id
LEFT JOIN track AS t ON download_history.track_id = t.id
WHERE (CAST(sqlc.narg('username') AS TEXT) IS NULL OR u.username = CAST(sqlc.narg('username') AS TEXT))
  AND (CAST(sqlc.narg('status') AS TEXT) IS NULL OR download_history.status = CAST(sqlc.narg('status') AS TEXT))
ORDER BY download_history.started_at DESC, download_history.rowid DESC
LIMIT sqlc.arg('max_rows');
