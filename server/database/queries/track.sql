-- name: InsertTrack :one
INSERT INTO track (
  title, normalized_title, artist_id, album_id, duration, track_number, disc_number,
  sample_rate, bitrate, channels, file_path, file_size, isrc, composer
) VALUES (
  sqlc.arg('title'), sqlc.arg('normalized_title'), sqlc.arg('artist_id'), 
  sqlc.arg('album_id'), sqlc.arg('duration'), sqlc.arg('track_number'),
  sqlc.arg('disc_number'), sqlc.arg('sample_rate'), sqlc.arg('bitrate'),
  sqlc.arg('channels'), sqlc.arg('file_path'), sqlc.arg('file_size'),
  sqlc.arg('isrc'), sqlc.arg('composer')
)
RETURNING *;

-- name: GetTrackByID :one
SELECT * FROM track
WHERE id = sqlc.arg('id')
LIMIT 1;

-- name: SearchTracksByTitle :many
SELECT * FROM track
WHERE LOWER(title) LIKE LOWER('%' || sqlc.arg('title') || '%')
ORDER BY title DESC;

-- name: SearchTracksByISRC :one
SELECT * FROM track
WHERE isrc = sqlc.arg('isrc')
LIMIT 1;

-- name: ListTracksByDate :many
SELECT * FROM track ORDER BY created_at;

-- name: TrackExistsByISRC :one
SELECT EXISTS (
  SELECT 1 FROM track WHERE isrc = sqlc.arg('isrc')
);

-- name: GetArtistByTrackID :one
SELECT artist.* FROM track
JOIN artist ON track.artist_id = artist.id
WHERE track.id = sqlc.arg('track_id');

-- name: GetAlbumByTrackID :one
SELECT album.* FROM track
JOIN album ON track.album_id = album.id
WHERE track.id = sqlc.arg('track_id');

-- name: UpdateTrackFilePath :exec
UPDATE track
SET file_path = sqlc.arg('file_path')
WHERE id = sqlc.arg('track_id');

-- name: DeleteTrack :exec
DELETE FROM track
WHERE id = sqlc.arg('id');

-- name: GetFirstTrackByAlbumID :one
SELECT * FROM track
WHERE album_id = sqlc.arg('album_id')
LIMIT 1;

-- name: FilterTracks :many
-- Same quality rule as ListTracksByUsername
WITH filtered AS (
  SELECT
    t.id,
    t.title,
    CAST(COALESCE(art.name, '') AS TEXT) AS artist,
    CAST(COALESCE(alb.title, '') AS TEXT) AS album,
    CAST(COALESCE(t.isrc, '') AS TEXT) AS isrc,
    t.file_path,
    CAST(COALESCE(t.sample_rate, 0) AS INTEGER) AS sample_rate,
    CAST(COALESCE(t.bitrate, 0) AS INTEGER) AS bitrate,
    CAST(CASE
      WHEN LOWER(t.file_path) LIKE '%.flac' THEN
        CASE WHEN t.sample_rate > 96000 THEN 4 WHEN t.sample_rate > 48000 THEN 3 ELSE 2 END
      WHEN t.bitrate >= 320 THEN 1
      ELSE 0
    END AS INTEGER) AS quality,
    CAST(LOWER(REPLACE(t.file_path, RTRIM(t.file_path, REPLACE(t.file_path, '.', '')), '')) AS TEXT) AS codec
  FROM track AS t
  LEFT JOIN artist AS art ON t.artist_id = art.id
  LEFT JOIN album AS alb ON t.album_id = alb.id
  WHERE (CAST(sqlc.narg('username') AS TEXT) IS NULL OR EXISTS (
      SELECT 1 FROM user_track AS ut
      JOIN "user" AS u ON ut.user_id = u.id
      WHERE ut.track_id = t.id AND u.username = CAST(sqlc.narg('username') AS TEXT)))
    AND (CAST(sqlc.narg('artist') AS TEXT) IS NULL
      OR LOWER(art.name) LIKE '%' || LOWER(CAST(sqlc.narg('artist') AS TEXT)) || '%')
    AND (CAST(sqlc.narg('album') AS TEXT) IS NULL
      OR LOWER(alb.title) LIKE '%' || LOWER(CAST(sqlc.narg('album') AS TEXT)) || '%')
)
SELECT * FROM filtered
WHERE CAST(sqlc.narg('quality_below') AS INTEGER) IS NULL
  OR quality < CAST(sqlc.narg('quality_below') AS INTEGER)
ORDER BY artist, album, title;

-- name: UpdateTrackFile :exec
UPDATE track
SET file_path = sqlc.arg('file_path'), sample_rate = sqlc.arg('sample_rate'),
  bitrate = sqlc.arg('bitrate'), channels = sqlc.arg('channels'), file_size = sqlc.arg('file_size')
WHERE id = sqlc.arg('track_id');
