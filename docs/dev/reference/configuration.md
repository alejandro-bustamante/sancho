# Configuration reference

This page lists the settings Sancho reads: environment variables, paths and the streamrip configuration.

## Application variables

`server/internal/config/config.go` resolves all paths and the port at startup. When `SANCHO_ENV=dev`, it reads variables from the environment; otherwise it uses fixed production values.

| Variable | Used when | Meaning |
|---|---|---|
| `SANCHO_ENV` | always | `dev` enables development values. Any other value (or unset) uses production values. |
| `HTTP_PORT` | `dev` | HTTP listen port |
| `DB_PATH` | `dev` | SQLite database file |
| `SANCHO_PATH` | `dev` | Root folder for libraries; `LibraryPath` is `<SANCHO_PATH>/library` |
| `FRONTEND_PATH` | `dev` | Folder with the built client (`index.html`, `_app`) |
| `SANCHO_SOURCE` | always | Default download source: `qobuz` or `deezer`. Empty or invalid uses `qobuz` (an invalid value logs a warning). Can be changed at runtime with `PUT /api/source`. |
| `SANCHO_API_KEY` | always | Optional key for every `/api` route. Empty disables the check. |

The Go application reads process environment variables only. It does not load `.env` files.

`RipConfigPath` is the streamrip configuration file the server rewrites on `PUT /api/credentials`: `~/.config/streamrip/config.toml` in production and `<home>/.config/streamrip/config.toml` in development.

## Fixed production values

| Setting | Value |
|---|---|
| `DBPath` | `/data/database.sancho` |
| `SanchoPath` | `/sancho` |
| `LibraryPath` | `/sancho/library` |
| `HttpPort` | `5400` |
| `FrontendPath` | `/app/build` |

The server creates the database folder if it does not exist and applies migrations from `server/migrations` (relative path `migrations` from the working directory, `/app` in the image).

## Development values (`server/compile.sh`)

| Variable | Value |
|---|---|
| `SANCHO_ENV` | `dev` |
| `HTTP_PORT` | `5400` |
| `DB_PATH` | `<repo root>/test/test_env/sancho_test.db` |
| `SANCHO_PATH` | `<repo root>/test/test_env/` |
| `FRONTEND_PATH` | `../client/build` |

The script also sets `CGO_ENABLED=1`.

## Client build variable

| Variable | Where | Meaning |
|---|---|---|
| `PUBLIC_API_IP` | client build environment and Docker build argument | API base URL used by the client (`client/src/lib/config.ts`). The release workflow passes it from a repository secret. |

## Provider variables (container runtime)

Set on the container; read by `entrypoint.sh` at start.

| Variable | Purpose |
|---|---|
| `QOBUZ_PASSWORD_OR_TOKEN` | Qobuz auth token or MD5 password hash |
| `QOBUZ_USER_ID` | Qobuz user ID (or email) |
| `QOBUZ_APP_ID` | Qobuz application ID |
| `QOBUZ_SECRETS` | Comma-separated list of Qobuz secrets |
| `DEEZER_ARL` | Deezer authentication cookie (ARL) |
| `SANCHO_SOURCE` | Default source: `qobuz` (default) or `deezer` |
| `SANCHO_API_KEY` | Optional key required on `/api` routes |

The Dockerfile declares empty defaults for `DEEZER_ARL` and `SANCHO_SOURCE="qobuz"`.

`entrypoint.sh` copies `/root/.config/streamrip/config.template.toml` (baked into the image from `config.template.toml` at the repository root) to `config.toml` and replaces these fields:

- `password_or_token` with `QOBUZ_PASSWORD_OR_TOKEN`
- `email_or_userid` with `QOBUZ_USER_ID`
- `app_id` with `QOBUZ_APP_ID`
- `secrets` with the comma-separated `QOBUZ_SECRETS` value formatted as a TOML string array
- `arl` with `DEEZER_ARL`

Empty variables print a warning and leave the template value. The template downloads into `/sancho`, sets default Qobuz quality `2` (16-bit/44.1 kHz) and default Deezer quality `1` with an empty `arl`. The configuration is written again at every container start, so changes made with `PUT /api/credentials` last until the container restarts.

## Docker image

- Build argument: `PUBLIC_API_IP` (passed to the client build stage).
- Volumes: `/data` (database), `/sancho` (libraries).
- Exposed port: `5400`.
- Entrypoint: `/usr/local/bin/entrypoint.sh`, which runs `sancho` after writing the streamrip configuration.
- The image contains the server binary, the built client in `/app/build`, `server/migrations`, streamrip (from the `sancho` branch of the streamrip fork), a static ffmpeg build and `config.template.toml`.

## Release pipeline variables

`.github/workflows/release.yml` uses:

| Secret | Purpose |
|---|---|
| `GITHUB_TOKEN` | Push to GitHub Container Registry and create the GitHub release |
| `DOCKERHUB_TOKEN` | Push to Docker Hub (`alebdc/sancho`) |
| `PUBLIC_API_IP` | Client build argument |

## Scripts in `server/`

| Script | Purpose |
|---|---|
| `compile.sh` | Sets development variables, builds `./bin` from `./cmd/sancho` and runs it |
| `generate.sh` | Runs `sqlc generate` |
| `migrate.sh` | Applies migrations manually to `database/database.sancho` |
| `clean_db.sh` | Replaces `database/database.sancho` with `database/database.sancho.backup` and copies the restored file back to the backup path |
