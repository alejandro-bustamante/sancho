# Run Sancho with Docker

This guide covers running the Sancho container, its volumes and variables, and how to upgrade or roll back.

## Volumes

| Container path | Contents |
|---|---|
| `/data` | SQLite database at `/data/database.sancho` |
| `/sancho` | Global library at `/sancho/library` and one `<username>_library` folder per user |

Both paths must be mounted. Everything you want to keep across container replacements lives in these two volumes.

## Environment variables

| Variable | Purpose |
|---|---|
| `QOBUZ_PASSWORD_OR_TOKEN` | Qobuz auth token, or the MD5 hash of the password |
| `QOBUZ_USER_ID` | Qobuz user ID (or email when token auth is off) |
| `QOBUZ_APP_ID` | Qobuz application ID |
| `QOBUZ_SECRETS` | Comma-separated Qobuz application secrets |
| `DEEZER_ARL` | Deezer authentication cookie (ARL) |
| `SANCHO_SOURCE` | Default download source: `qobuz` (default) or `deezer` |
| `SANCHO_API_KEY` | Optional key required on every `/api` route (sent as `X-API-Key` or `Authorization: Bearer`). The web interface does not send it. |

At every container start, `entrypoint.sh` copies the streamrip template configuration and replaces the provider values with these variables, then starts the server. If a variable is empty, the container prints a warning and keeps the template value.

You can change the source and credentials through the API (`PUT /api/source`, `PUT /api/credentials`) while the container runs. Those changes last until the container restarts.

The application reads only process environment variables. It does not load `.env` files.

## Port

The server listens on port `5400`. Publish it with `-p 5400:5400` or publish it on another host port. The client is built with the API base URL in the build argument `PUBLIC_API_IP`; in the official image it points to the public API address.

## Upgrade

The database schema migrates automatically when the server starts. To upgrade:

1. Stop and remove the old container: `docker rm -f sancho`.
2. Pull the new image: `docker pull alebdc/sancho:latest`.
3. Start a new container with the same volumes and variables.

Migrations run before the server starts serving requests. If a migration fails, the container exits and logs the error.

## Roll back

Run the previous image tag with the same volumes:

```bash
docker run -d -p 5400:5400 --name=sancho \
  --volume /path/to/config:/data \
  --volume /path/to/libraries:/sancho \
  --env QOBUZ_PASSWORD_OR_TOKEN="..." \
  --env QOBUZ_USER_ID="..." \
  --env QOBUZ_APP_ID="..." \
  --env QOBUZ_SECRETS="..." \
  alebdc/sancho:<previous-tag>
```

Image tags follow semantic versions. Rolling back across a schema migration keeps the newer database schema; back up `/data/database.sancho` before an upgrade if you need to move back safely.

## Back up

Copy `/data` and `/sancho` while the container is stopped. Both together contain all user data and music files.
