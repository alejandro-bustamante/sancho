# Architecture as built

This page describes how Sancho is organized in the code today and how a request moves through it. The target architecture and vocabulary are in `guidelines/architecture.md`; this page records the current implementation, including places where it differs from that target.

## Layout

- `server/cmd/sancho/main.go`: entry point. Creates the database folder, runs migrations, opens the SQLite connection, builds services and controllers, and starts Gin.
- `server/cmd/updater/main.go`: standalone tool that reads the ISRC tag of `.flac` and `.mp3` files, fetches data from the Deezer API and rewrites their tags.
- `server/internal/api/routes.go`: route registration and the handler interfaces it consumes.
- `server/internal/api/controller/`: HTTP handlers (`music.go`, `library.go`, `user.go`, `proxy.go`, `settings.go`) and service interfaces (`interfaces.go`).
- `server/internal/api/middleware/cors.go`: CORS middleware (wildcard origin).
- `server/internal/api/middleware/apikey.go`: optional API key check for every `/api` route.
- `server/internal/service/`: `streamrip.go` (search, download, download tracker, Deezer samples, history), `upgrade.go` (replace a track file with a better quality download), `indexer.go` (metadata reading and registration), `file_manager.go` (rename, move, link, delete, replace), `thumbnail_service.go` (ffmpeg thumbnails and tracker), `normalizer.go` (text normalization).
- `server/internal/repository/`: sqlc-generated `Queries`, row models and prepared statements.
- `server/internal/model/`: domain structs, search DTOs, status and action types, and row mappers.
- `server/internal/config/config.go`: global package variables with development and production path sets, the default source (`SANCHO_SOURCE`, mutable at runtime) and `APIKey`.
- `client/`: SvelteKit static app (`ssr = false`), one route (`+page.svelte`) that switches three views through the navigation store, stores under `client/src/lib/stores`, components under `client/src/lib/components`, and the API base URL in `client/src/lib/config.ts`.
- `test/`: fixture generator for local development.
- `Dockerfile`, `entrypoint.sh`, `.github/workflows/release.yml`: image build, streamrip configuration at start, release automation.

## Dependency wiring

`main.go` injects dependencies by hand:

1. `db.New(conn)` gives the sqlc `Queries`.
2. `FileManager` receives the raw `*sql.DB` (for transactions) and `Queries`.
3. `Indexer` receives `Queries` and `FileManager`.
4. `Streamrip` receives `Indexer`, `FileManager` and `Queries`.
5. `ThumbnailService` receives `Queries`.
6. Controllers receive the services and, in the case of the library and user controllers, `Queries` directly.

`api.RegisterRoutes` accepts small interfaces for the three main handlers, so the HTTP layer does not depend on the concrete handler types.

## Download flow

`POST /api/downloads` calls `MusicHandler.DownloadSingleTrack`, which calls `Streamrip.EnsureTrackForUser`.

1. `Indexer.IsTrackInLibrary` checks for the ISRC in `track`.
2. `IsTrackLinkedToUserByUsernameAndISRC` checks the `user_track` table.
3. Existing and linked: returns action `noop` (HTTP 200, status `exists`).
4. Existing but not linked: `FileManager.LinkTrackToUser` renames and moves the file into place, creates the relative link and inserts `user_track`; returns action `linked` (HTTP 202, status `linking`).
5. New track: the service creates a download ID, runs `rip --no-db id <source> track <id>`, and in a goroutine parses the path between `---BEGIN JSON---` and `---END JSON---`, stats the file, calls `Indexer.IndexFile`, links the track to the user, records `download_history` with the source as `service`, and updates the in-memory `DownloadTracker`. Returns action `downloading`. Failures record a `failed` history row with the error; a `noop` result records no history.

The source is `qobuz` or `deezer`; the request can select it and otherwise the server uses the default source. A mutex (`ripMu`) lets only one download or upgrade run at a time, so a new download waits until the running one finishes. Rip errors include the tail of both stdout and stderr, because some errors go to stdout. History rows for `linked` and `download` flows use status `success`.

Status is kept in a mutex-protected map; entries are removed 15 minutes after the job finishes. The client polls the status endpoint every second.

## Upgrade flow

`POST /api/tracks/:trackId/upgrade` calls `Streamrip.UpgradeTrack`. It starts a background job with a new download ID and responds `202`. The job holds `ripMu`, creates a temporary folder under `SANCHO_PATH`, and runs `rip --folder <tmp> --no-db -q <max> id <source> track <id>` with the highest quality each source accepts (`qobuz`: 4, `deezer`: 2). It rejects output that contains `Persistent error` as an incomplete download.

It then validates the file: the duration must differ by 5 seconds or less from the stored track duration when that value exists, and the quality level must be higher than the current file's. `FileManager.ReplaceTrackFile` keeps the old base name (the extension can change), fails if the target path already exists, backs up the old file as `<path>.old`, moves the new file into place, updates `file_path`, `sample_rate`, `bitrate`, `channels` and `file_size` in the track row and the symlinks of every user linked to the track in one transaction, and restores the old file and symlinks on failure. The outcome is recorded in `download_history` (quality capped at `3`).

## Settings and credentials

`GET /api/source` and `PUT /api/source` read and change the default source in memory. `PUT /api/credentials` rejects empty values and values with line breaks, then rewrites the keys `email_or_userid`/`password_or_token` (Qobuz) or `arl` (Deezer) in `RipConfigPath` using a temporary file and rename. Both changes last until the container restarts.

## Indexing and metadata

`Indexer.IndexFile` reads tags and audio properties with taglib, requires an ISRC, resolves Deezer artist and album IDs through `https://api.deezer.com/track/isrc:<isrc>`, inserts artist and album rows when they are new (album track count from the Deezer album endpoint), and inserts the track row with normalized text. `NormalizeText` lowercases, strips diacritics, replaces punctuation with spaces and collapses spaces.

`RegisterLocalTrack` handles files found by folder indexing: it calls `IndexFile`, renames the file to the library format, moves it into the global library, links it to the user and records a `transfered` history row. If the ISRC already exists, it links the existing track instead.

## File layout and removal

`FileManager.renameTrack` renames a file to `NN. Title - Artist.<ext>` after removing `< > : " / \ | ? *`. `moveTrackToLibrary` builds `<SANCHO_PATH>/library/<artist>/<album>/`, moves the file and updates `file_path`. `LinkTrackToUser` creates `<SANCHO_PATH>/<username>_library/...` with a relative symlink to the global file and stores the relative symlink target in `user_track.symlink_path`.

`DeleteTrackForUser` removes the user link and `user_track` row, removes empty folders, and when no user links to the track deletes the physical file, the track row and orphan album and artist rows inside a transaction.

## Thumbnails

`ThumbnailService` selects albums with `album_art_path IS NULL`, takes the first track of each album, runs `ffmpeg ... -map 0:v:0 -frames:v 1 -vf scale=iw/4:ih/4` to write `cover_thumb.jpg` next to the album files, and stores that absolute path in `album_art_path`. Failures store `/dev/null`. Progress lives in an in-memory tracker.

## Client behavior

- The auth store keeps the signed-in username in `localStorage` as `currentUser`.
- Search, download, library, settings, thumbnails and the audio player call the API directly with `fetch` and `API_IP` from `PUBLIC_API_IP`.
- The library view reads the album art URL by taking the part of `album_art_path` after `/library/` and pointing to `<API_IP>/library/<path>`.
- The audio player sets `<audio src>` to `<API_IP>/api/tracks/<id>/stream`.

## Known differences from the target architecture

These behaviors exist in the code today and differ from `guidelines/architecture.md`:

- `LibraryHandler` and `UserHandler` call sqlc `Queries` directly instead of going through services.
- `DELETE /api/users` and `PATCH /api/users/:id` are empty handlers.
- API routes have no session check; the username is supplied by the client in paths and bodies. `POST /api/auth` only checks credentials and returns no token. The optional `SANCHO_API_KEY` check is the only route guard.
- `GET /api/proxy` fetches any URL supplied by the client.
- CORS allows every origin (`*`).
- Search in the music handler is fixed to media type `track`; the provider is `qobuz`, `deezer` or the default source.
- Interface copy is in Spanish while comments and code identifiers are mixed Spanish and English.
- `config` exposes package-level variables instead of a constructed value.
- No automated tests exist; `test/main.go` duplicates the schema for the fixture.
- `cmd/updater` is not built into the Docker image; it is run from source.
