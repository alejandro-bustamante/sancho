# Local development

This tutorial shows how to build the client, prepare the test fixture and run the server on your machine.

## Requirements

- Go 1.24 or newer and a C compiler (SQLite uses CGO).
- Node.js 20 or newer with npm.
- `sqlc` and `migrate` only if you regenerate queries or run migrations by hand.

## 1. Build the client

The client is a static SvelteKit app. It reads the API base URL from the public environment variable `PUBLIC_API_IP` at build time.

```bash
export PUBLIC_API_IP=http://localhost:5400
cd client
npm ci
npm run build
```

The output goes to `client/build`.

## 2. Prepare the test fixture

`server/compile.sh` runs the server in development mode against `test/test_env`. The program in `test/` creates that folder with a SQLite database, sample libraries, user folders with symbolic links and album cover files.

The program copies `cover.jpg` from its working directory, so put a `cover.jpg` image in `test/` first.

```bash
cd test
./compile.sh
./setup_test_env
```

This creates `test/test_env/sancho_test.db` and `test/test_env/library`, plus user folders for the sample users in `test/test_data.json`.

## 3. Run the server

```bash
cd server
./compile.sh
```

The script sets the development environment:

| Variable | Value |
|---|---|
| `SANCHO_ENV` | `dev` |
| `HTTP_PORT` | `5400` |
| `DB_PATH` | `<repo>/test/test_env/sancho_test.db` |
| `SANCHO_PATH` | `<repo>/test/test_env/` |
| `FRONTEND_PATH` | `../client/build` |

It builds `server/bin/sancho` and starts it. The server applies pending migrations from `server/migrations`, opens the database and serves the API, the client and `/library` on `http://localhost:5400`.

Run the script from the `server/` folder: the migration source path is relative (`file://migrations`).

## 4. Sign in

Open `http://localhost:5400` and sign in with one of the sample users in `test/test_data.json` (for example `alejandro`, password `password123`).

## Next steps

- Change the schema: [Add a database migration](../how-to/add-a-database-migration.md).
- Look up endpoints: [HTTP API reference](../reference/http-api.md).
- Look up variables and paths: [Configuration reference](../reference/configuration.md).
