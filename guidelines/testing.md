# Testing

> What gets tested, how, and with what tooling, including what must be covered before a change counts as done. It covers testing philosophy and setup — not a log of the tests that currently exist.

## Philosophy

The project has no automated test suite yet. Tests, once added, target business logic and data access rather than UI rendering: normalization, parsing of external command output, deduplication and linking rules, and repository queries. User-visible flows are checked by hand against the fixture environment.

## Tooling

- Go's standard `testing` package is the default test runner. No test framework or mocking library is configured yet.
- The `test/` program creates a local development environment (SQLite database, library files, album covers, user symlinks); it is a fixture generator, not a test suite.
- The client has `npm run check` (svelte-check) and `npm run lint` for static checks, and no test runner.

## Levels of coverage expected

- No automated coverage is required yet, because no test setup exists.
- When a change adds business logic to a service, add unit tests for it in the same change and set up the testing tooling if it does not exist yet.
- Changes to the library layout, link creation or deletion rules require a check against the `test/` fixture environment, run manually and described in the plan's acceptance criteria.
- Client changes require `npm run lint` and `npm run check` to pass.

## Running tests

There is no Test command yet; the Test field in `AGENTS.md` says "none yet". Once Go tests exist, the Test command becomes `cd server && go test ./...`.
