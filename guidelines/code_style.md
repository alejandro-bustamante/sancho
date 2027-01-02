# Code Style

> Conventions and patterns for writing code in this project: language, formatting, naming, module structure, error handling. It covers *how* code is written — not what the code currently does (`docs/dev/`) and not how the system is structured at a high level (`architecture.md`).

## Language

All project content is in English: documentation, plans, comments, commit messages and code identifiers. User-visible interface copy is the only exception: it stays in Spanish. Existing Spanish comments, logs and interface strings follow the same rule; align comments and logs when you touch the file.

## Formatting & tooling

- **Go**: standard `gofmt` formatting. There is no Go linter configured.
- **Server queries**: sqlc generates `server/internal/repository/` from `server/database/queries/` using `server/sqlc.yaml`. Regenerate with `server/generate.sh`.
- **Client**: ESLint and Prettier. Configs are `client/eslint.config.js` and `client/.prettierrc` (tabs, single quotes, no trailing commas, print width 100). Run `npm run lint`, `npm run format` and `npm run check` in `client/`.
- **JavaScript tooling**: npm with the committed `package-lock.json` and `client/.npmrc` (`engine-strict=true`).

## Naming conventions

- **Go packages**: lowercase, single word, under `server/internal/` (`api`, `controller`, `middleware`, `service`, `repository`, `model`, `config`).
- **Go files**: lower snake case, named after their main type or concern (`file_manager.go`, `streamrip.go`, `music.go`).
- **Go types and functions**: exported identifiers in CamelCase; constructors named `New<Type>`; request and response structs named `<Action>Request` or `<Thing>Response`.
- **SQL**: tables are lowercase singular (`user`, `artist`, `album`, `track`, `user_track`, `download_history`); columns and indexes use snake case; search columns end in `normalized_`.
- **JSON**: snake_case field names, for example `downloadId`, `albums_art_path` and `sample_url` as used by the existing API.
- **HTTP routes**: under `/api`, resource nouns with parameters, for example `POST /api/downloads`, `GET /api/users/:username/tracks`.
- **Svelte/TypeScript**: components in PascalCase (`TrackCard.svelte`); stores and functions in camelCase; DTO types in `client/src/lib/stores/types.ts`.
- **Environment variables**: upper snake case with the `SANCHO_` prefix for application settings (`SANCHO_ENV`, `SANCHO_PATH`, `HTTP_PORT`, `DB_PATH`, `FRONTEND_PATH`) and the `QOBUZ_` prefix for provider credentials.
- **Domain terms**: take them from the Glossary in `architecture.md` (track, library, user library, link, indexing, provider).

## Module/file structure

- **Go**: one package per responsibility, one file per main type or theme. Exported constructors receive their dependencies as arguments (database handle, `*db.Queries`, other services). HTTP handler contracts are declared as small interfaces next to route registration in `server/internal/api/routes.go`.
- **SQL**: one file per table in `server/database/queries/` with named queries; migrations in numbered up/down pairs.
- **Client**: components in `client/src/lib/components/`, stores in `client/src/lib/stores/`, the API base URL in `client/src/lib/config.ts`. One page (`routes/+page.svelte`) switches views through the navigation store; the audio player lives in the layout.
- **Scripts**: shell scripts in `server/` (`compile.sh`, `generate.sh`, `migrate.sh`) and `test/` (`compile.sh`).

## Error handling

- **Go**: return errors wrapped with context using `fmt.Errorf("...: %w", err)`. Log at the boundary (controller, background goroutine) and return a JSON body with `error` and, when useful, `details` with the proper HTTP status code.
- **Background work**: long tasks (downloads, indexing, thumbnails) run in goroutines with a background context. Failures are logged, recorded in the tracker status or `download_history`, and never crash the server.
- **Client**: check `res.ok` on every `fetch` call and show failures to the user through the notifications store.

## Security & secrets

- Provider credentials enter the process only as environment variables (`QOBUZ_PASSWORD_OR_TOKEN`, `QOBUZ_USER_ID`, `QOBUZ_APP_ID`, `QOBUZ_SECRETS`). `entrypoint.sh` writes them into the streamrip configuration at container start. Secrets never appear in code, the repository, the Docker image or logs. `.env`, `config.toml` and `server/.env` are git-ignored.
- User passwords are stored as bcrypt hashes.
- Request input is validated with Gin binding tags before use.
- Filenames derived from metadata are sanitized before they are used on disk.
- Destructive filesystem actions (removing files or links) only touch paths derived from the configured `SANCHO_PATH` and the library layout.

## Patterns to follow

- Manual dependency injection in `server/cmd/sancho/main.go`: open the database, build services, build controllers, register routes.
- Consumer-side interfaces for handlers and services, defined next to the code that consumes them, so tests can substitute fakes.
- Database transactions with `queries.WithTx(tx)` for multi-step deletes.
- In-memory trackers behind a mutex for progress reporting (downloads, thumbnails).
- External commands with `os/exec`, arguments passed as separate slices (never shell strings), and stdout parsed as JSON.
- Paths resolved from `internal/config`; text normalized with `service.NormalizeText` before storing normalized columns.
- Relative symbolic links from user folders to the global library.

## Patterns to avoid

- Editing files in `server/internal/repository/` by hand; they are generated by sqlc.
- Business logic, SQL or filesystem access inside controllers.
- Raw SQL outside `server/database/queries/` and the generated repository.
- Hardcoding filesystem paths in services instead of reading them from configuration.
- Copying audio files into user folders.
- Running external commands through a shell or building commands by string concatenation.
- Calling `context.Background()` where the request context is still valid; background goroutines are the exception.
