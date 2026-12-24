-- name: GetTrackQuality :one
SELECT * FROM track_quality
WHERE track_id = sqlc.arg('track_id');

-- name: UpsertTrackQuality :exec
INSERT INTO track_quality (
  track_id, codec, bit_depth, sample_rate, bitrate, level, wanted_level,
  max_available_level, max_checked_at, status, source, source_track_id, checked_at, error
) VALUES (
  sqlc.arg('track_id'), sqlc.arg('codec'), sqlc.arg('bit_depth'), sqlc.arg('sample_rate'),
  sqlc.arg('bitrate'), sqlc.arg('level'), sqlc.arg('wanted_level'),
  sqlc.arg('max_available_level'), sqlc.arg('max_checked_at'), sqlc.arg('status'),
  sqlc.arg('source'), sqlc.arg('source_track_id'), sqlc.arg('checked_at'), sqlc.arg('error')
)
ON CONFLICT(track_id) DO UPDATE SET
  codec = excluded.codec, bit_depth = excluded.bit_depth, sample_rate = excluded.sample_rate,
  bitrate = excluded.bitrate, level = excluded.level, wanted_level = excluded.wanted_level,
  max_available_level = excluded.max_available_level, max_checked_at = excluded.max_checked_at,
  status = excluded.status, source = excluded.source, source_track_id = excluded.source_track_id,
  checked_at = excluded.checked_at, error = excluded.error;

-- name: SetTrackQualityMax :exec
UPDATE track_quality
SET max_available_level = sqlc.arg('max_available_level'), max_checked_at = sqlc.arg('max_checked_at'),
    status = sqlc.arg('status')
WHERE track_id = sqlc.arg('track_id');

-- name: SetTrackQualitySource :exec
UPDATE track_quality
SET source = sqlc.arg('source'), source_track_id = sqlc.arg('source_track_id')
WHERE track_id = sqlc.arg('track_id');

-- name: ListTracksWithoutQuality :many
SELECT t.id, t.file_path FROM track t
LEFT JOIN track_quality q ON q.track_id = t.id
WHERE q.track_id IS NULL AND t.id > sqlc.arg('after_id')
ORDER BY t.id
LIMIT sqlc.arg('max_rows');

-- name: ListTracksForScan :many
SELECT id, file_path FROM track
WHERE id > sqlc.arg('after_id')
ORDER BY id
LIMIT sqlc.arg('max_rows');

-- name: CountTracksWithoutQuality :one
SELECT COUNT(*) FROM track t
LEFT JOIN track_quality q ON q.track_id = t.id
WHERE q.track_id IS NULL;

-- name: CountTracks :one
SELECT COUNT(*) FROM track;

-- name: ListTracksToCheckAvailable :many
SELECT t.id, t.isrc FROM track t
JOIN track_quality q ON q.track_id = t.id
WHERE q.max_available_level IS NULL AND t.isrc IS NOT NULL AND t.isrc != ''
  AND (q.max_checked_at IS NULL OR q.max_checked_at < sqlc.arg('older_than'))
ORDER BY COALESCE(q.level, -1), t.id
LIMIT sqlc.arg('max_rows');

-- name: ListTracksPage :many
SELECT t.id, t.title, art.name AS artist, alb.title AS album, t.isrc, t.duration, t.file_size,
       q.codec, q.bit_depth, q.sample_rate, q.bitrate, q.level, q.wanted_level,
       q.max_available_level, q.status, q.source, q.source_track_id, q.checked_at, q.error
FROM track t
LEFT JOIN artist art ON t.artist_id = art.id
LEFT JOIN album alb ON t.album_id = alb.id
LEFT JOIN track_quality q ON q.track_id = t.id
WHERE t.id > sqlc.arg('after_id')
  AND (sqlc.narg('user_id') IS NULL
       OR EXISTS (SELECT 1 FROM user_track ut WHERE ut.track_id = t.id AND ut.user_id = sqlc.narg('user_id')))
  AND (sqlc.narg('isrc') IS NULL OR t.isrc = sqlc.narg('isrc'))
  AND (sqlc.narg('status') IS NULL OR q.status = sqlc.narg('status'))
ORDER BY t.id
LIMIT sqlc.arg('max_rows');

-- name: GetTrackWithQuality :one
SELECT t.id, t.title, art.name AS artist, alb.title AS album, t.isrc, t.duration, t.file_size,
       q.codec, q.bit_depth, q.sample_rate, q.bitrate, q.level, q.wanted_level,
       q.max_available_level, q.status, q.source, q.source_track_id, q.checked_at, q.error
FROM track t
LEFT JOIN artist art ON t.artist_id = art.id
LEFT JOIN album alb ON t.album_id = alb.id
LEFT JOIN track_quality q ON q.track_id = t.id
WHERE t.id = sqlc.arg('id');

-- name: ListTrackIDsByQualityStatus :many
SELECT track_id FROM track_quality
WHERE status = sqlc.arg('status') AND track_id IN (SELECT id FROM track)
ORDER BY COALESCE(level, -1), track_id
LIMIT sqlc.arg('max_rows');

-- name: CountTracksByQualityStatus :one
SELECT COUNT(*) FROM track_quality
WHERE status = sqlc.arg('status') AND track_id IN (SELECT id FROM track);

-- name: ListTrackOwners :many
SELECT ut.user_id, u.username, ut.symlink_path FROM user_track ut
JOIN "user" u ON u.id = ut.user_id
WHERE ut.track_id = sqlc.arg('track_id')
ORDER BY ut.user_id;

-- name: UpdateUserTrackSymlink :exec
UPDATE user_track
SET symlink_path = sqlc.arg('symlink_path')
WHERE user_id = sqlc.arg('user_id') AND track_id = sqlc.arg('track_id');

-- name: UpdateTrackFile :exec
UPDATE track
SET file_path = sqlc.arg('file_path'), file_size = sqlc.arg('file_size'), duration = sqlc.arg('duration'),
    sample_rate = sqlc.arg('sample_rate'), bitrate = sqlc.arg('bitrate'), channels = sqlc.arg('channels')
WHERE id = sqlc.arg('id');

-- name: GetTrackByFilePath :one
SELECT * FROM track
WHERE file_path = sqlc.arg('file_path')
LIMIT 1;

-- name: GetLiveUpgradeJobForTrack :one
SELECT * FROM download_job
WHERE action = 'upgrade' AND track_id = sqlc.arg('track_id')
  AND status IN ('queued', 'downloading', 'indexing')
LIMIT 1;
