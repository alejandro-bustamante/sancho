package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func getJSON(h *harness, path string) (int, jsonMap) {
	w := h.do("GET", path, "")
	var m jsonMap
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func tracksOf(m jsonMap) []jsonMap {
	var out []jsonMap
	for _, x := range m["tracks"].([]any) {
		out = append(out, x.(jsonMap))
	}
	return out
}

func idsOf(ts []jsonMap) string {
	var s []string
	for _, t := range ts {
		s = append(s, fmt.Sprint(t["id"]))
	}
	return strings.Join(s, ",")
}

// seedQuality: track 1 is ok (FLAC 16/44.1), 2 is below (MP3 128), 3 has no row.
func seedQuality(t *testing.T, h *harness) {
	h.seedUsers(t)
	h.seedLibrary(t, 3)
	h.exec(t, `INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x'), (1, 2, 'y'), (2, 2, 'z')`)
	h.exec(t, `INSERT INTO track_quality (track_id, codec, bit_depth, sample_rate, bitrate, level, wanted_level, max_available_level, status, source, source_track_id, checked_at)
		VALUES (1, 'flac', 16, 44100, 900, 2, 2, NULL, 'ok', 'qobuz', 'Q1', '2026-12-01 10:00:00+00:00')`)
	h.exec(t, `INSERT INTO track_quality (track_id, codec, sample_rate, bitrate, level, wanted_level, max_available_level, status, checked_at, error)
		VALUES (2, 'mp3', 44100, 128, 0, 2, 3, 'below', '2026-12-01 10:00:00+00:00', NULL)`)
}

func TestV1TracksListAndGet(t *testing.T) {
	h := newHarness(t, "", false)
	seedQuality(t, h)

	code, m := getJSON(h, "/api/v1/tracks")
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	ts := tracksOf(m)
	if idsOf(ts) != "1,2,3" || m["next_cursor"] != nil {
		t.Fatalf("tracks: %v", m)
	}
	for _, k := range []string{"id", "title", "artist", "album", "isrc", "duration_ms", "file_size", "quality"} {
		if _, ok := ts[0][k]; !ok {
			t.Errorf("track lacks %s", k)
		}
	}
	q, _ := ts[0]["quality"].(jsonMap)
	want := jsonMap{"codec": "flac", "bit_depth": 16.0, "sample_rate": 44100.0, "bitrate": 900.0, "level": 2.0,
		"wanted_level": 2.0, "max_available_level": nil, "status": "ok", "source": "qobuz", "source_track_id": "Q1", "error": nil}
	for k, v := range want {
		if q[k] != v {
			t.Errorf("quality.%s = %v, want %v", k, q[k], v)
		}
	}
	if q["checked_at"] == nil {
		t.Error("quality.checked_at missing")
	}
	if ts[1]["quality"].(jsonMap)["max_available_level"] != 3.0 || ts[1]["quality"].(jsonMap)["status"] != "below" {
		t.Errorf("quality of track 2: %v", ts[1]["quality"])
	}
	if ts[2]["quality"] != nil {
		t.Errorf("a track never read has quality null: %v", ts[2]["quality"])
	}

	for path, want := range map[string]string{
		"/api/v1/tracks?user=bob":                              "2",
		"/api/v1/tracks?user=alice":                            "1,2",
		"/api/v1/tracks?isrc=I3":                               "3",
		"/api/v1/tracks?quality_status=below":                  "2",
		"/api/v1/tracks?quality_status=ok&user=alice":          "1",
		"/api/v1/tracks?quality_status=max_available":          "",
		"/api/v1/tracks?quality_status=unknown":                "",
		"/api/v1/tracks?user=bob&quality_status=below&isrc=I2": "2",
	} {
		code, m := getJSON(h, path)
		if code != 200 || idsOf(tracksOf(m)) != want {
			t.Errorf("%s: %d %q, want %q", path, code, idsOf(tracksOf(m)), want)
		}
	}
	// Paging by id.
	_, p1 := getJSON(h, "/api/v1/tracks?limit=2")
	cur, _ := p1["next_cursor"].(string)
	if idsOf(tracksOf(p1)) != "1,2" || cur == "" {
		t.Fatalf("page 1: %v", p1)
	}
	_, p2 := getJSON(h, "/api/v1/tracks?limit=2&cursor="+cur)
	if idsOf(tracksOf(p2)) != "3" || p2["next_cursor"] != nil {
		t.Errorf("page 2: %v", p2)
	}
	for path, want := range map[string]struct {
		code int
		err  string
	}{
		"/api/v1/tracks?quality_status=great": {400, "invalid_request"},
		"/api/v1/tracks?limit=0":              {400, "invalid_request"},
		"/api/v1/tracks?limit=501":            {400, "invalid_request"},
		"/api/v1/tracks?cursor=%25%25":        {400, "invalid_request"},
		"/api/v1/tracks?user=ghost":           {404, "user_not_found"},
		"/api/v1/tracks/999":                  {404, "not_found"},
		"/api/v1/tracks/abc":                  {404, "not_found"},
	} {
		code, m := getJSON(h, path)
		if code != want.code || errCodeOf(m) != want.err {
			t.Errorf("%s: %d %v", path, code, m)
		}
	}

	// One track: same block plus the users that have it.
	code, one := getJSON(h, "/api/v1/tracks/2")
	users, _ := one["users"].([]any)
	if code != 200 || one["id"] != 2.0 || len(users) != 2 || users[0] != "alice" || users[1] != "bob" ||
		one["quality"].(jsonMap)["level"] != 0.0 {
		t.Errorf("track 2: %d %v", code, one)
	}
	if _, one := getJSON(h, "/api/v1/tracks/3"); one["quality"] != nil {
		t.Errorf("track 3: %v", one)
	}
}

func TestV1Upgrades(t *testing.T) {
	h := newHarness(t, "", false)
	seedQuality(t, h)

	code, job := post(h, "/api/v1/tracks/2/upgrade", "")
	if code != 202 || job["action"] != "upgrade" || job["status"] != "queued" || job["track_id"] != 2.0 ||
		job["user"] != "alice" || job["quality"] != 4.0 || job["source"] != "qobuz" || job["isrc"] != "I2" {
		t.Fatalf("upgrade: %d %v", code, job)
	}
	// Repeating returns the same job, with or without a body.
	_, again := post(h, "/api/v1/tracks/2/upgrade", `{"source":"qobuz"}`)
	if again["id"] != job["id"] {
		t.Errorf("a repeated upgrade gave another job: %v", again)
	}
	// It shows in the queue like any job.
	_, list := getJSON(h, "/api/v1/downloads?status=queued")
	if len(jobsOf(list)) != 1 || jobsOf(list)[0]["action"] != "upgrade" {
		t.Errorf("downloads: %v", list)
	}

	for name, c := range map[string]struct {
		path, body string
		code       int
		err        string
	}{
		"no owner":        {"/api/v1/tracks/3/upgrade", "", 409, "conflict"},
		"unknown track":   {"/api/v1/tracks/999/upgrade", "", 404, "not_found"},
		"bad id":          {"/api/v1/tracks/x/upgrade", "", 404, "not_found"},
		"bad source":      {"/api/v1/tracks/1/upgrade", `{"source":"tidal"}`, 400, "invalid_request"},
		"bad quality":     {"/api/v1/tracks/1/upgrade", `{"quality":9}`, 400, "invalid_request"},
		"deezer quality":  {"/api/v1/tracks/1/upgrade", `{"source":"deezer","quality":3}`, 400, "invalid_request"},
		"unknown field":   {"/api/v1/tracks/1/upgrade", `{"x":1}`, 400, "invalid_request"},
		"broken json":     {"/api/v1/tracks/1/upgrade", `{"source":`, 400, "invalid_request"},
		"batch both":      {"/api/v1/upgrades", `{"track_ids":[1],"quality_status":"below"}`, 400, "invalid_request"},
		"batch none":      {"/api/v1/upgrades", `{}`, 400, "invalid_request"},
		"batch bad state": {"/api/v1/upgrades", `{"quality_status":"great"}`, 400, "invalid_request"},
		"batch bad id":    {"/api/v1/upgrades", `{"track_ids":[0]}`, 400, "invalid_request"},
		"batch unknown":   {"/api/v1/upgrades", `{"track_ids":[1],"x":1}`, 400, "invalid_request"},
		"batch 101": {"/api/v1/upgrades", `{"track_ids":[` + strings.TrimSuffix(strings.Repeat("1,", 101), ",") + `]}`,
			400, "invalid_request"},
	} {
		code, m := post(h, c.path, c.body)
		if code != c.code || errCodeOf(m) != c.err {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}

	// Batch by ids: queued, skipped with reason.
	code, m := post(h, "/api/v1/upgrades", `{"track_ids":[1,2,3,999],"quality":3}`)
	if code != 202 || m["batch_id"] == "" || len(jobsOf(m)) != 2 || m["matched"] != nil {
		t.Fatalf("batch: %d %v", code, m)
	}
	skipped := map[string]string{}
	for _, s := range m["skipped"].([]any) {
		sm := s.(jsonMap)
		skipped[fmt.Sprint(sm["track_id"])] = sm["reason"].(string)
	}
	if skipped["3"] != "no_owner" || skipped["999"] != "not_found" || len(skipped) != 2 {
		t.Errorf("skipped: %v", skipped)
	}
	for _, j := range jobsOf(m) {
		if j["id"] == job["id"] { // the live job of track 2 comes back as it was
			continue
		}
		if j["quality"] != 3.0 || j["track_id"] != 1.0 {
			t.Errorf("job: %v", j)
		}
	}

	// By status. Track 2 has a live job; the same one comes back.
	code, m = post(h, "/api/v1/upgrades", `{"quality_status":"below","source":"qobuz"}`)
	if code != 202 || len(jobsOf(m)) != 1 || jobsOf(m)[0]["id"] != job["id"] || m["matched"] != 1.0 {
		t.Errorf("by status: %d %v", code, m)
	}
	// Nothing to queue: 200 and the reasons.
	code, m = post(h, "/api/v1/upgrades", `{"track_ids":[3]}`)
	if code != 200 || len(jobsOf(m)) != 0 || len(m["skipped"].([]any)) != 1 {
		t.Errorf("nothing queued: %d %v", code, m)
	}
	h.exec(t, `UPDATE track_quality SET status = 'max_available' WHERE track_id = 1`)
	h.exec(t, `DELETE FROM download_job`)
	code, m = post(h, "/api/v1/tracks/1/upgrade", "")
	if code != 409 || errCodeOf(m) != "conflict" {
		t.Errorf("track at its maximum: %d %v", code, m)
	}
}

func TestV1ScanFillsQualityRows(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	h.seedLibrary(t, 2) // their files do not exist

	code, st := getJSON(h, "/api/v1/tracks/scan")
	if code != 200 || st["running"] != false || st["started_at"] != nil {
		t.Fatalf("idle state: %d %v", code, st)
	}
	code, st = post(h, "/api/v1/tracks/scan", "")
	if code != 202 || st["mode"] != "all" || st["check_available"] != false {
		t.Fatalf("start: %d %v", code, st)
	}
	st = waitScanDone(t, h)
	if st["processed"] != 2.0 || st["total"] != 2.0 || st["unreadable"] != 2.0 || st["finished_at"] == nil {
		t.Errorf("progress: %v", st)
	}
	_, m := getJSON(h, "/api/v1/tracks")
	for _, tr := range tracksOf(m) {
		q := tr["quality"].(jsonMap)
		if q["status"] != "unknown" || q["error"] != "file_missing" || q["level"] != nil || q["wanted_level"] != 2.0 {
			t.Errorf("quality: %v", q)
		}
	}
	_, m = getJSON(h, "/api/v1/tracks?quality_status=unknown")
	if idsOf(tracksOf(m)) != "1,2" {
		t.Errorf("unknown: %v", m)
	}

	// Opt in to the look-up of the best quality. Here rip fails, which is
	// reported and stops the look-up after three tries.
	h.queue.CheckInterval = time.Millisecond
	code, st = post(h, "/api/v1/tracks/scan", `{"check_available":true}`)
	if code != 202 || st["check_available"] != true {
		t.Fatalf("start with check: %d %v", code, st)
	}
	st = waitScanDone(t, h)
	if st["check_available"] != true || st["processed"] != 2.0 {
		t.Errorf("progress: %v", st)
	}
	if code, m := post(h, "/api/v1/tracks/scan", `{"check":true}`); code != 400 || errCodeOf(m) != "invalid_request" {
		t.Errorf("unknown field: %d %v", code, m)
	}
}

func waitScanDone(t *testing.T, h *harness) jsonMap {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, st := getJSON(h, "/api/v1/tracks/scan")
		if st["running"] == false && st["finished_at"] != nil {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan did not finish: %v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestV1QualityRoutesNeedTheKey(t *testing.T) {
	h := newHarness(t, apiKey, false)
	for _, r := range [][2]string{
		{"GET", "/api/v1/tracks"}, {"GET", "/api/v1/tracks/1"}, {"POST", "/api/v1/tracks/1/upgrade"},
		{"POST", "/api/v1/upgrades"}, {"POST", "/api/v1/tracks/scan"}, {"GET", "/api/v1/tracks/scan"},
	} {
		w := h.do(r[0], r[1], `{}`)
		if w.Code != 401 || errCode(t, w) != "unauthorized" {
			t.Errorf("%s %s without key: %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
	h.seedUsers(t)
	h.seedLibrary(t, 1)
	if w := h.do("GET", "/api/v1/tracks", "", "Authorization", "Bearer "+apiKey); w.Code != 200 {
		t.Errorf("with the key: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/v1/tracks/scan", "", "X-API-Key", apiKey); w.Code != 200 {
		t.Errorf("scan state with the key: %d %s", w.Code, w.Body)
	}
}

func TestOpenAPIDocumentsQualityRoutes(t *testing.T) {
	h := newHarness(t, "", false)
	body := h.do("GET", "/api/v1/openapi.yaml", "").Body.String()
	for _, p := range []string{"/api/v1/tracks:", "/api/v1/tracks/{id}:", "/api/v1/tracks/{id}/upgrade:",
		"/api/v1/upgrades:", "/api/v1/tracks/scan:", "Quality levels", "max_available", "not_better", "check_available"} {
		if !strings.Contains(body, p) {
			t.Errorf("openapi.yaml lacks %s", p)
		}
	}
}
