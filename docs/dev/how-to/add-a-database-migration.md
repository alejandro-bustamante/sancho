# Add a database migration

This guide shows how to change the SQLite schema and regenerate the Go data-access code.

## 1. Create the migration pair

Migrations live in `server/migrations/` as numbered pairs:

```text
NNNN_short_description.up.sql
NNNN_short_description.down.sql
```

Take the next free number after the existing files (the last one is `0007_create_indexes`). Write both directions:

- `.up.sql`: the change to apply, for example `ALTER TABLE` or `CREATE TABLE`.
- `.down.sql`: how to undo it.

Never edit a migration that has already been applied. Add a new migration instead. The server applies pending migrations automatically at startup (`runMigrations` in `server/cmd/sancho/main.go`).

To apply them by hand against the development database in `server/database/database.sancho`, run:

```bash
cd server
./migrate.sh
```

## 2. Add or change SQL queries

Queries are plain SQL files in `server/database/queries/`, one file per table. Each query has a name and a return kind:

```sql
-- name: GetTrackByID :one
SELECT * FROM track
WHERE id = sqlc.arg('id')
LIMIT 1;
```

Use `:one` for one row, `:many` for a list and `:exec` for statements without a returned row. Check the existing files for the naming and argument style.

## 3. Regenerate the repository

```bash
cd server
./generate.sh
```

This runs `sqlc generate` with `server/sqlc.yaml`. The schema comes from `server/migrations/` and the output goes to `server/internal/repository/`.

Generated files (`*.sql.go`, `db.go`, `models.go`, `querier.go`) must not be edited by hand. If sqlc is not installed, install it first; the generated code header notes the sqlc version used (`v1.29.0`).

## 4. Use the new code

Call the generated methods through `*db.Queries` inside services. `queries.WithTx(tx)` returns a `Queries` bound to a transaction when a change needs several statements together, as in `FileManager.DeleteTrackForUser`.

## 5. Verify

- Start the server in development mode (`cd server && ./compile.sh`); the new migration runs on startup.
- Run `go build ./...` in `server/` to confirm all packages compile.
- If the model types changed, update the mappers in `server/internal/model/mappers.go`.
