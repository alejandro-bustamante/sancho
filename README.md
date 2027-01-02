# Sancho

Sancho is a web application to download and manage music for several users. Each user has a personal folder with symbolic links into one global library, so a track is stored once and shared by everyone who wants it.

The project brief — what Sancho is, who it is for, its scope, non-goals and success criteria — lives in [`AGENTS.md`](AGENTS.md). It is kept in one place only; this file does not repeat it.

## Features

- Music download through [streamrip](https://github.com/nathom/streamrip). Qobuz is the default provider; Deezer is also supported.
- Multi-user support: each user links tracks into their own folder without duplicating files.
- Web single-page app built with SvelteKit and Tailwind CSS.
- Go backend with Gin, sqlc and golang-migrate.
- SQLite database with no external database service.
- Single Docker container deployment.

## Requirements

- [Docker](https://www.docker.com/) to run the image.
- [Go](https://go.dev/) 1.24 or newer and a C compiler (CGO is required by SQLite) for local development.
- [Node.js](https://nodejs.org/) 20 or newer and npm for the client. The Docker build uses npm with `package-lock.json`.

## Getting started

### Run Sancho with Docker

```bash
docker run -d -p 5400:5400 \
  --name=sancho \
  --volume /folder/to/config:/data \
  --volume /folder/to/libraries:/sancho \
  --env QOBUZ_PASSWORD_OR_TOKEN="your_qobuz_token" \
  --env QOBUZ_USER_ID="qobuz_user_id" \
  --env QOBUZ_APP_ID="qobuz_app_id" \
  --env QOBUZ_SECRETS="secret1,secret2" \
  --restart=unless-stopped \
  alebdc/sancho:latest
```

- `/data` holds the SQLite database (`/data/database.sancho`).
- `/sancho` holds the global library (`/sancho/library`) and one `<username>_library` folder per user.
- `QOBUZ_PASSWORD_OR_TOKEN`, `QOBUZ_USER_ID`, `QOBUZ_APP_ID` and `QOBUZ_SECRETS` (comma-separated) are written into the streamrip configuration at container start by `entrypoint.sh`.
- Optional: `DEEZER_ARL` for Deezer, `SANCHO_SOURCE` (`qobuz` by default, or `deezer`) and `SANCHO_API_KEY` to require a key on every `/api` route.
- The server listens on port `5400`.
- The HTTP API is described in [`docs/dev/reference/http-api.md`](docs/dev/reference/http-api.md); all settings are in [`docs/dev/reference/configuration.md`](docs/dev/reference/configuration.md).

### Develop locally

The client and the server are built separately:

```bash
cd client && npm ci && npm run build
cd server && go build -o ./bin ./cmd/sancho
```

Run the server in development mode (use the same commands as the `Commands` section of `AGENTS.md`):

```bash
cd server && ./compile.sh
```

The development script sets `SANCHO_ENV=dev` and points the database, library and frontend to the local test environment (`test/test_env` and `client/build`). The `test/` program builds that fixture environment. The server applies database migrations from `server/migrations` at startup.

Useful commands:

```bash
cd client && npm run lint     # ESLint and Prettier check
cd client && npm run check    # svelte-check
cd client && npm run format   # Prettier write
cd server && ./generate.sh    # regenerate sqlc code from SQL queries
cd server && ./migrate.sh     # apply migrations manually
```

## Agents and contributors

- Start with [`AGENTS.md`](AGENTS.md); it points to the workflow and everything else.
- Documentation lives under `docs/`, organized as described in `guidelines/documentation.md`.
