package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/mattn/go-sqlite3"
)

// dump returns every row of the tables as text, to compare before and after.
func dump(t *testing.T, conn *sql.DB, tables ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tb := range tables {
		rows, err := conn.Query(`SELECT * FROM "` + tb + `" ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		var sb strings.Builder
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&sb, vals...)
		}
		rows.Close()
		out[tb] = sb.String()
	}
	return out
}

func brokenRefs(t *testing.T, conn *sql.DB) int {
	t.Helper()
	rows, err := conn.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	return n
}

func schemaVersion(t *testing.T, conn *sql.DB) (v int, dirty bool) {
	t.Helper()
	if err := conn.QueryRow(`SELECT version, dirty FROM schema_migrations`).Scan(&v, &dirty); err != nil {
		t.Fatal(err)
	}
	return
}

// The real database is at version 7 and has foreign keys that point to
// deleted rows. Migrations 0008 and 0009 must run with foreign keys on (as
// main does), leave every existing row and table alone and only add tables.
func TestMigrations0008And0009OnDatabaseWithBrokenReferences(t *testing.T) {
	t.Chdir("../..") // main reads the migrations from ./migrations
	dbPath := filepath.Join(t.TempDir(), "database.sancho")

	// Database at version 7, built with the real migrations.
	setup, err := sql.Open("sqlite3", "file:"+dbPath+"?cache=shared&_fk=0")
	if err != nil {
		t.Fatal(err)
	}
	driver, err := sqlite.WithInstance(setup, &sqlite.Config{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithDatabaseInstance("file://migrations", "sqlite3", driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(7); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO user (id, username, password_hash) VALUES (1, 'andres', 'x'), (2, 'ana', 'x'), (3, 'luis', 'x')`,
		`INSERT INTO artist (id, deezer_id, name, normalized_name) VALUES (1, '10', 'Queen', 'queen')`,
		`INSERT INTO album (id, deezer_id, title, normalized_title, artist_id) VALUES (1, '20', 'Opera', 'opera', 1)`,
		`INSERT INTO track (id, title, normalized_title, artist_id, album_id, file_path, isrc) VALUES
			(1, 'A', 'a', 1, 1, '/sancho/library/a.flac', 'I1'), (2, 'B', 'b', 1, 1, '/sancho/library/b.mp3', 'I2')`,
		`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x'), (1, 2, 'y'), (2, 1, 'z')`,
		// download_history rows of tracks that were deleted later, as in the real one.
		`INSERT INTO download_history (id, user_id, track_id, quality, status, service) VALUES
			('h1', 1, 1, 2, 'success', 'qobuz'), ('h2', 1, 900, 2, 'success', 'qobuz'),
			('h3', 2, 901, 1, 'success', 'qobuz'), ('h4', 3, NULL, NULL, 'failed', 'qobuz')`,
	} {
		if _, err := setup.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tables := []string{"user", "artist", "album", "track", "user_track", "download_history"}
	before := dump(t, setup, tables...)
	brokenBefore := brokenRefs(t, setup)
	if brokenBefore != 2 {
		t.Fatalf("test setup: %d broken references, want 2", brokenBefore)
	}
	var schemaBefore string
	setup.QueryRow(`SELECT group_concat(sql, ';') FROM (SELECT sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY name)`).Scan(&schemaBefore)
	setup.Close()

	// The migration, the way the server runs it.
	if err := runMigrations(dbPath); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	conn, err := sql.Open("sqlite3", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if v, dirty := schemaVersion(t, conn); v != 9 || dirty {
		t.Fatalf("version = %d dirty = %v", v, dirty)
	}
	after := dump(t, conn, tables...)
	for _, tb := range tables {
		if before[tb] != after[tb] {
			t.Errorf("rows of %s changed:\n%s\n---\n%s", tb, before[tb], after[tb])
		}
	}
	if n := brokenRefs(t, conn); n != brokenBefore {
		t.Errorf("broken references: %d before, %d after", brokenBefore, n)
	}
	// Existing tables and indexes keep their exact definition.
	var schemaAfter string
	conn.QueryRow(`SELECT group_concat(sql, ';') FROM (SELECT sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' AND name NOT LIKE '%download_job%' AND name NOT LIKE '%track_quality%' ORDER BY name)`).Scan(&schemaAfter)
	if schemaBefore != schemaAfter {
		t.Errorf("an existing table or index changed:\n%s\n---\n%s", schemaBefore, schemaAfter)
	}

	// The new table and its indexes work.
	insert := func(id, key, status string) error {
		_, err := conn.Exec(`INSERT INTO download_job (id, user_id, source, source_track_id, quality, status, action, created_at, updated_at)
			VALUES (?, 1, 'qobuz', ?, 2, ?, 'download', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, id, key, status)
		return err
	}
	if err := insert("j1", "k", "queued"); err != nil {
		t.Fatal(err)
	}
	if err := insert("j2", "k", "downloading"); err == nil {
		t.Error("two live jobs of the same song must not fit")
	}
	if err := insert("j3", "k", "failed"); err != nil {
		t.Errorf("a finished job must fit next to a live one: %v", err)
	}
	if err := insert("j4", "other", "bogus"); err == nil {
		t.Error("status must be checked")
	}
	var idx int
	conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'download_job' AND name LIKE 'idx_download_job_%'`).Scan(&idx)
	if idx != 4 {
		t.Errorf("indexes of download_job: %d", idx)
	}
	// Upgrade jobs fit too (migration 0008 allows the action).
	if _, err := conn.Exec(`INSERT INTO download_job (id, user_id, source, source_track_id, quality, status, action, track_id, created_at, updated_at)
		VALUES ('up1', 1, 'qobuz', 'track:1', 4, 'queued', 'upgrade', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`); err != nil {
		t.Errorf("an upgrade job must fit: %v", err)
	}
	conn.Exec(`DELETE FROM download_job`)

	// track_quality: statuses are checked, a deleted track takes its row along
	// (the trigger works with foreign keys off, as the server runs).
	qins := func(id int, status string) error {
		_, err := conn.Exec(`INSERT INTO track_quality (track_id, level, status, checked_at) VALUES (?, 2, ?, CURRENT_TIMESTAMP)`, id, status)
		return err
	}
	for i, st := range []string{"ok", "below", "max_available", "unknown"} {
		if i == 3 {
			i = 900 // a track that does not exist: no foreign key to stop it
		}
		if err := qins(i+1, st); err != nil {
			t.Errorf("status %s must fit: %v", st, err)
		}
	}
	if err := qins(5, "bogus"); err == nil {
		t.Error("status must be checked")
	}
	if err := qins(1, "ok"); err == nil {
		t.Error("one row per track")
	}
	if _, err := conn.Exec(`INSERT INTO track (id, title, normalized_title, artist_id, album_id, file_path, isrc) VALUES (50, 'Z', 'z', 1, 1, '/sancho/library/z.flac', 'I50')`); err != nil {
		t.Fatal(err)
	}
	if err := qins(50, "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM track WHERE id = 50`); err != nil {
		t.Fatal(err)
	}
	var left int
	conn.QueryRow(`SELECT COUNT(*) FROM track_quality WHERE track_id = 50`).Scan(&left)
	if left != 0 {
		t.Error("the quality row of a deleted track must go with it")
	}
	conn.Exec(`DELETE FROM track_quality`)
	conn.Close()

	// Down: both tables go, nothing else.
	down, _ := sql.Open("sqlite3", "file:"+dbPath+"?cache=shared&_fk=1")
	defer down.Close()
	driver, err = sqlite.WithInstance(down, &sqlite.Config{})
	if err != nil {
		t.Fatal(err)
	}
	m, err = migrate.NewWithDatabaseInstance("file://migrations", "sqlite3", driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-2); err != nil {
		t.Fatalf("down: %v", err)
	}
	if v, _ := schemaVersion(t, down); v != 7 {
		t.Errorf("version after down = %d", v)
	}
	var gone int
	down.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name LIKE '%download_job%' OR name LIKE '%track_quality%'`).Scan(&gone)
	if gone != 0 {
		t.Error("download_job or track_quality was not dropped")
	}
	var schemaDown string
	down.QueryRow(`SELECT group_concat(sql, ';') FROM (SELECT sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY name)`).Scan(&schemaDown)
	if schemaBefore != schemaDown {
		t.Errorf("the schema after the down migrations is not the one of version 7:\n%s\n---\n%s", schemaBefore, schemaDown)
	}
	again := dump(t, down, tables...)
	for _, tb := range tables {
		if before[tb] != again[tb] {
			t.Errorf("down changed %s", tb)
		}
	}
}
