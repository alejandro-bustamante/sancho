# HTTP API reference

The server exposes a JSON API under `/api`, plus static routes for the client and the library. All routes are registered in `server/internal/api/routes.go`.

## Common behavior

- Requests and responses use JSON unless noted. Request bodies need `Content-Type: application/json`.
- Error responses have the shape `{"error": "<message>", "details": "<optional detail>"}` unless noted.
- CORS headers allow any origin, any method and the `Content-Type` and `Authorization` headers. `OPTIONS` requests receive `204`.
- There is no authentication token or session check on API routes. The client signs in by calling `POST /api/auth` and then sends the username in the path or body of later requests.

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
{ "id": "<provider track id>", "isrc": "<ISRC>", "user": "<username>", "quality": 2 }
```

Responses:

- `200` with `{"downloadId": "...", "status": "exists", "message": "..."}` — the user already links to the track.
- `202` with `"status": "linking"` — the track exists in the library; the user link is being created.
- `202` with `"status": "downloading"` — a new download started.
- `400` — invalid body.
- `500` — the download could not start or its state is unknown.

### `GET /api/downloads/:id/status`

Returns the in-memory status of a download.

Response: `{"downloadId": "...", "status": "<state>"}`. When the state is `failed`, the response adds `"error": "<message>"`.

States: `downloading`, `indexing`, `success`, `failed`, `canceled`, `transfered`. Unknown IDs return an empty status. Status entries are kept in memory and expire 15 minutes after creation for new downloads. The UI polls this endpoint every second.

### `GET /api/search?q=<text>`

Searches Qobuz tracks through streamrip (`rip --no-db search --stdout qobuz track <text>`).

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

- `400` — missing `q` or the search failed.

### `GET /api/search/:isrc/sample`

Looks up a short preview URL on the Deezer public API.

- `200` — `{"message": "Búsqueda completada", "sample_url": "<url>"}`.
- `400` — the lookup failed.

## Library

### `POST /api/index`

Registers audio files already on disk. Request body:

```json
{ "path": "<folder>", "user": "<username>", "service": "qobuz", "quality": 2 }
```

Returns `202` immediately; the walk runs in the background. Audio extensions handled: `.mp3`, `.flac`, `.ogg`, `.m4a`, `.wav`, `.aiff`, `.alac`. Files already in the database are linked to the user instead of inserted again.

- `400` — invalid body.

### `GET /api/tracks`

Returns all track rows from the database sorted by creation date (the `track` table rows as defined by sqlc).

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
    "album_art_path": { "String": "/sancho/library/.../cover_thumb.jpg", "Valid": true } }
]
```

Rows mirror the sqlc row type: nullable fields arrive as `{ "Type": value, "Valid": bool }`. Results are sorted by artist, album and track number. An empty result is returned as `[]`.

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
