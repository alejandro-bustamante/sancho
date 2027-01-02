# HTTP API reference

The server exposes a JSON API under `/api`, plus static routes for the client and the library. All routes are registered in `server/internal/api/routes.go`.

## Common behavior

- Requests and responses use JSON unless noted. Request bodies need `Content-Type: application/json`.
- Error responses have the shape `{"error": "<message>", "details": "<optional detail>"}` unless noted.
- CORS headers allow any origin, any method and the `Content-Type`, `Authorization` and `X-API-Key` headers. `OPTIONS` requests receive `204`.
- API routes use an optional API key from `SANCHO_API_KEY`. When it is set, every `/api` route needs `X-API-Key: <key>` or `Authorization: Bearer <key>`; a missing or wrong key returns `401` with `{"error": "unauthorized"}`. The web client does not send the key. When the variable is empty, no key is checked.
- There is no session token on API routes. The client signs in by calling `POST /api/auth` and then sends the username in the path or body of later requests.
- The download source is `qobuz` or `deezer`. When a request omits `source`, the server uses the default source from `SANCHO_SOURCE` (`qobuz` by default), which can be changed at runtime with `PUT /api/source`.
- Quality levels used by tracks and filters: `4` FLAC above 96 kHz, `3` FLAC above 48 kHz up to 96 kHz, `2` other FLAC, `1` lossy at 320 kbps or more, `0` lower lossy. The codec is the file extension in lower case.
- Downloads and upgrades run one at a time. A new download or upgrade waits until the running one finishes.

## Proxy

### `GET /api/proxy?url=<url>`

Fetches the given URL from the server and returns its status code, `Content-Type` and body.

- `400` — missing `url` parameter.
- `502` — the request failed.
- `500` — copy of the response failed.

## Music

### `POST /api/downloads`

Starts a download for one track.

Request body:

```json
{ "id": "<provider track id>", "isrc": "<ISRC>", "user": "<username>", "quality": 2, "source": "qobuz" }
```

`source` is optional; an unknown value returns `400`.

Responses:

- `200` with `{"downloadId": "...", "status": "exists", "message": "..."}` — the user already links to the track.
- `202` with `"status": "linking"` — the track exists in the library; the user link is being created.
- `202` with `"status": "downloading"` — a new download started.
- `400` — invalid body.
- `500` — the download could not start or its state is unknown.

### `GET /api/downloads/:id/status`

Returns the in-memory status of a download.

Response: `{"downloadId": "...", "status": "<state>"}`. When the state is `failed`, the response adds `"error": "<message>"`.

States: `downloading`, `indexing`, `success`, `failed`, `canceled`, `transfered`. Unknown IDs return an empty status. Status entries for downloads and upgrades are kept in memory and expire 15 minutes after the job finishes. The UI polls this endpoint every second.

### `GET /api/downloads?user=&status=&limit=`

Lists download history, newest first. `user` and `status` are optional filters. `limit` defaults to `50` and is capped at `500`.

- `200` — list of entries; each entry has the `download_history` fields plus `username` and `title`.
- `400` — `limit` is not a positive number.
- `500` — database error.

### `GET /api/source`

Returns the current default source: `{"source": "qobuz"}` or `{"source": "deezer"}`.

### `PUT /api/source`

Changes the default source until the server restarts. Request body: `{"source": "deezer"}`.

- `200` — `{"source": "<source>"}`.
- `400` — the source is not `qobuz` or `deezer`.

### `PUT /api/credentials`

Rewrites the streamrip configuration file (`RipConfigPath`) with new credentials. The values are not logged. Changes last until the container restarts; `entrypoint.sh` writes the container variables again on start.

- Qobuz: `{"source": "qobuz", "user_id": "...", "token": "..."}` writes `email_or_userid` and `password_or_token`.
- Deezer: `{"source": "deezer", "arl": "..."}` writes `arl`.

Responses:

- `200` — `{"message": "credentials updated for <source>"}`.
- `400` — invalid source or missing value.
- `500` — the configuration file could not be updated (for example, a key is missing in the file).

### `GET /api/search?q=<text>&source=`

Searches tracks through streamrip (`rip --no-db search --stdout <source> track <text>`). `source` is optional and defaults to the current default source. Deezer results map `artist.name` and `album.cover_small` to `artist` and `image`.

Response `200`:

```json
{
  "message": "Búsqueda completada",
  "results": [
    { "title": "...", "artist": "...", "album": "...", "duration": 0,
      "image": "<cover url>", "track_id": "<provider id>", "source": "qobuz", "isrc": "..." }
  ]
}
```

- `400` — missing `q`, an unknown `source` or the search failed.

### `GET /api/search/:isrc/sample`

Looks up a short preview URL on the Deezer public API.

- `200` — `{"message": "Búsqueda completada", "sample_url": "<url>"}`.
- `400` — the lookup failed.

### `POST /api/tracks/:trackId/upgrade`

Downloads a track again and replaces the library file when the new file has a higher quality level.

Request body: `{"id": "<search result track id>", "source": "qobuz"}`. `source` is optional.

Responses:

- `202` — `{"downloadId": "...", "status": "downloading"}`.
- `400` — invalid track ID, invalid body or unknown `source`.
- `404` — track not found.
- `500` — the upgrade could not start.

The job downloads to a temporary folder under `SANCHO_PATH` with the highest quality level the source accepts (`qobuz`: 4, `deezer`: 2), then checks the following before replacing the file:

- The length differs by 5 seconds or less from the stored track duration when the track has a duration (a different song is rejected).
- An output that reports `Persistent error` is rejected as an incomplete download.
- The new quality level is higher than the current one; otherwise the job fails with `not better`.
- The target path (old base name with the new extension) must not already exist.
- The old file is renamed to `<path>.old` and restored if any step fails; the user symlinks are also restored.
- The new file keeps the old base name, which can change the extension. The track row gets the new `file_path`, `sample_rate`, `bitrate`, `channels` and `file_size`.
- All users linked to the track get their symlink moved to the new file, and the track row and `user_track` rows are updated in one transaction.
- The result is recorded in `download_history` with status `success` or `failed`. The stored quality is capped at `3` because of the table constraint.

Check the result with `GET /api/downloads/:id/status`.

## Library

### `POST /api/index`

Registers audio files already on disk. Request body:

```json
{ "path": "<folder>", "user": "<username>", "service": "qobuz", "quality": 2 }
```

Returns `202` immediately; the walk runs in the background. Audio extensions handled: `.mp3`, `.flac`, `.ogg`, `.m4a`, `.wav`, `.aiff`, `.alac`. Files already in the database are linked to the user instead of inserted again.

- `400` — invalid body.

### `GET /api/tracks?user=&artist=&album=&quality_below=`

Returns track rows. With no query parameters, it returns all rows from the database sorted by creation date (the `track` table rows as defined by sqlc).

When at least one of `user`, `artist`, `album` or `quality_below` is present, it returns filtered rows sorted by artist, album and title, with these fields: `id`, `title`, `artist`, `album`, `isrc`, `file_path`, `sample_rate`, `bitrate`, `quality` and `codec`.

- `user` — only tracks linked to that username.
- `artist` and `album` — case-insensitive substring match.
- `quality_below` — only tracks with a quality level lower than this number.
- `400` — `quality_below` is not a number.
- `500` — database error.

### `POST /api/library/check`

Checks which ISRCs a user already has. Request body: `{"user": "andres", "isrcs": ["..."]}`. The list is required and accepts up to 500 ISRCs.

Response `200` — one entry per ISRC in request order: `{"isrc": "...", "status": "owned|in_library|missing", "track_id": 1}`.

- `owned` — the user links to the track.
- `in_library` — the track exists in the global library, linked to another user; `track_id` is set.
- `missing` — no track with that ISRC exists; `track_id` is `null`.

`400` — invalid body or more than 500 ISRCs. `500` — database error.

### `GET /api/tracks/search?q=<text>`

Case-insensitive substring search on the track title.

- `200` — list of track rows.
- `400` — missing `q`.
- `500` — database error.

### `GET /api/users/:username/tracks`

Returns the tracks linked to a user. Response `200`:

```json
[
  { "id": 1, "title": "...",
    "duration": { "Int64": 369000, "Valid": true },
    "artist": { "String": "...", "Valid": true },
    "album": { "String": "...", "Valid": true },
    "album_art_path": { "String": "/sancho/library/.../cover_thumb.jpg", "Valid": true },
    "quality": 2, "codec": "flac" }
]
```

Rows mirror the sqlc row type: nullable fields arrive as `{ "Type": value, "Valid": bool }`. `quality` and `codec` are computed from `file_path`, `sample_rate` and `bitrate` (see the quality levels in Common behavior). Results are sorted by artist, album and track number. An empty result is returned as `[]`.

### `DELETE /api/users/:username/tracks/:trackId`

Removes the link between the user and the track, removes the link file and cleans empty folders. Removes the physical file, the track row and orphan album and artist rows when no user links to the track.

- `200` — `{"message": "Canción eliminada de la librería correctamente"}`.
- `400` — invalid track ID.
- `500` — removal failed.

### `GET /api/tracks/:trackId/stream`

Serves the audio file of a track. Gin handles the content type, length and range requests for seeking.

- `404` — track not found or audio file missing.
- `400` — invalid track ID.
- `500` — database error.

### `POST /api/library/thumbnails`

Starts the background thumbnail job. Does nothing if a job is already running.

- `202` — `{"message": "Album thumbnail generation started in the background."}`.

### `GET /api/library/thumbnails/status`

Response `200`: `{"isRunning": false, "processed": 0, "total": 0, "error": ""}`.

## Users

### `POST /api/users`

Registers a user. Request body: `{"username": "...", "password": "...", "email": "..."}` (all required; the password is stored as a bcrypt hash).

- `201` — `{"message": "User was successfully created.", "username": "...", "createdAt": "..."}`.
- `400` — invalid body or the user could not be inserted (for example, a duplicate username or email).

### `POST /api/auth`

Checks a username and password. Request body: `{"username": "...", "password": "..."}`.

- `200` — `{"message": "User successfully authenticated."}`.
- `401` — wrong username or password.
- `400` — invalid body or user lookup error.
- `500` — password check error.

### `DELETE /api/users`

The handler exists but has no implementation: it returns an empty response and deletes nothing.

### `PATCH /api/users/:id`

The handler exists but has no implementation: it returns an empty response and updates nothing.

## Non-API routes

- `GET /library/*` — static files from the library path (`LibraryPath`).
- `GET /_app/*` and `GET /favicon.ico` — built client assets.
- Any other path returns the client `index.html` (single-page app fallback).
