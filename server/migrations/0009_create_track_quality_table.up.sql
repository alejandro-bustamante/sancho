-- Quality of the file of each track. Only adds a table, an index and a
-- trigger: no existing table or row is touched. track_id has no foreign key
-- on purpose: the real database has foreign keys that point to deleted rows
-- and the server runs with foreign key checks off, so a cascade would never
-- fire. The trigger removes the row when its track is deleted instead.
CREATE TABLE track_quality (
    track_id INTEGER PRIMARY KEY,
    codec TEXT, -- flac, mp3, ...
    bit_depth INTEGER,
    sample_rate INTEGER, -- Hz
    bitrate INTEGER, -- kbit/s
    level INTEGER, -- actual level 0..4 (see openapi.yaml); NULL when the file cannot be read
    wanted_level INTEGER NOT NULL DEFAULT 2,
    max_available_level INTEGER, -- NULL = unknown
    max_checked_at TIMESTAMP, -- last time the maximum was looked up
    status TEXT NOT NULL CHECK(status IN ('ok', 'below', 'max_available', 'unknown')),
    source TEXT, -- source where source_track_id lives
    source_track_id TEXT,
    checked_at TIMESTAMP NOT NULL,
    error TEXT -- file_missing, unreadable_file...
);

CREATE INDEX idx_track_quality_status ON track_quality(status, track_id);

CREATE TRIGGER trg_track_quality_delete AFTER DELETE ON track
BEGIN
    DELETE FROM track_quality WHERE track_id = OLD.id;
END;
