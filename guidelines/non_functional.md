# Non-functional requirements

> The qualities the system must meet beyond what it does — performance, security, compliance, availability and the like — stated as targets and rules the code must respect. It does not say how they are achieved (`architecture.md`, `code_style.md`) nor how testing works in general (`testing.md`). It exists only if such requirements matter to the project, and only the categories that matter appear in it.

## Compatibility & deployment

- The project ships as a single Docker image built for `linux/amd64` on GitHub Actions runners. A change must keep `docker build .` producing a self-contained runtime image with the server, client, migrations, streamrip and ffmpeg inside.
- Production paths are fixed: `/data/database.sancho`, `/sancho`, `/app/build`. Fresh containers must work by mounting only the `/data` and `/sancho` volumes.
- The image must start with no configuration beyond the four `QOBUZ_*` variables and expose port `5400`.
- Verified by: building the image and starting a container with both volumes and test credentials.

## Availability & reliability

- Persistent state lives only in the mounted volumes. Replacing or upgrading the container must keep the database and library intact; migrations run automatically at startup and must be safe when there are no pending changes.
- A failure must never lose the database or library: a failed download, indexing run or thumbnail job is recorded (status or `download_history`) and the server keeps serving other requests.
- Concurrent requests for the same track must not create duplicate physical files or duplicate `user_track` rows; deduplication relies on ISRC and the `(user_id, track_id)` primary key.
- Long-running jobs (downloads, indexing, thumbnails) run in the background and report status without blocking HTTP responses.
- Verified by: running repeat downloads of the same track for different users against the fixture environment and checking one physical file and one link per user.
