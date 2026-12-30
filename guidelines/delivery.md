# Delivery

> How code gets from a commit to running software: continuous integration, deployment, environments, versioning and releases. It states the pipeline's intent and rules — not its configuration (link to it), not the build and test commands (`AGENTS.md`) and not the test strategy (`testing.md`). It exists only if a pipeline builds or deploys the project.

## Continuous integration

There is no CI on branches or pull requests; build, lint and tests are run by hand before a release. The only pipeline is the release workflow in `.github/workflows/release.yml`, triggered by pushing a version tag.

## Environments

- **Local development**: `SANCHO_ENV=dev`. Paths come from environment variables set by `server/compile.sh`; data lives in the fixture environment under `test/test_env`.
- **Production**: the published Docker image. Fixed paths: database at `/data/database.sancho`, libraries at `/sancho`, client at `/app/build`, HTTP port `5400`. Data persists in the `/data` and `/sancho` volumes.
- There is no staging environment.

## Deployment

- Deployment is manual: pull or run the image with the required volumes and environment variables. See `README.md`.
- The image is multi-stage: static ffmpeg build, client build, Go server build, streamrip wheel from the `sancho` branch of the streamrip fork, and a minimal Alpine runtime.
- The client is built with the build argument `PUBLIC_API_IP`, taken from the repository secret of the same name; it sets the API base URL in the client.
- **Rollback**: run the previous image tag. The database runs migrations automatically at startup, so a rollback that crosses a schema migration must account for the old schema.
- No approval gate exists in the pipeline beyond holding the right to push tags to the repository.

## Versioning & releases

- Semantic versioning with tags of the form `vMAJOR.MINOR.PATCH`. The workflow trigger matches exactly three numeric parts.
- To cut a release:
  1. Add a `## [vX.Y.Z] - YYYY-MM-DD` section to `CHANGELOG.md` at the top of the file. The pipeline extracts this section as the GitHub release body and fails if it is missing.
  2. Commit the changelog on `main`.
  3. Push the tag `vX.Y.Z`.
- The pipeline builds and pushes the image to GitHub Container Registry (`ghcr.io/<owner>/<repo>`) and Docker Hub (`alebdc/sancho`) with semver tags, and creates a published GitHub release.
- `CHANGELOG.md` is required by the pipeline; keep it updated for every release.

## Secrets & permissions

- Pipeline secrets: `DOCKERHUB_TOKEN` (Docker Hub push), `PUBLIC_API_IP` (client API base URL) and the automatic `GITHUB_TOKEN` (GHCR package push, release creation).
- The workflow needs `contents: write` and `packages: write` permissions. Only people allowed to push tags can publish releases.
- Provider credentials (`QOBUZ_*`) are runtime environment variables supplied by the deployer; they are not part of the image or the pipeline.
- Rules for secrets in code are in `code_style.md`.
