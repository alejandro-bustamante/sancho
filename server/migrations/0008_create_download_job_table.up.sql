-- Persistent download queue. Only adds a table and its indexes: no existing
-- table or row is touched. track_id has no foreign key on purpose (tracks can
-- be deleted while their jobs stay as history).
CREATE TABLE download_job (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL,
    source TEXT NOT NULL,
    source_track_id TEXT NOT NULL,
    isrc TEXT NOT NULL DEFAULT '',
    quality INTEGER NOT NULL, -- level asked, already limited to the plan
    status TEXT NOT NULL CHECK(status IN ('queued', 'downloading', 'indexing', 'success', 'failed', 'canceled')),
    action TEXT NOT NULL CHECK(action IN ('download', 'link', 'noop', 'upgrade')),
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    error_code TEXT,
    error_message TEXT, -- redacted
    warning TEXT,
    track_id INTEGER,
    batch_id TEXT,
    retry_at TIMESTAMP, -- do not start before this time (backoff)
    created_at TIMESTAMP NOT NULL,
    started_at TIMESTAMP,
    finished_at TIMESTAMP,
    updated_at TIMESTAMP NOT NULL,
    FOREIGN KEY (user_id) REFERENCES user(id)
);

CREATE INDEX idx_download_job_user_status ON download_job(user_id, status);
CREATE INDEX idx_download_job_status_created ON download_job(status, created_at);
CREATE INDEX idx_download_job_batch ON download_job(batch_id);

-- At most one live job per user and source track.
CREATE UNIQUE INDEX idx_download_job_live ON download_job(user_id, source, source_track_id)
    WHERE status IN ('queued', 'downloading', 'indexing');
