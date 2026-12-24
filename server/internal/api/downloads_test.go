package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type jsonMap = map[string]any

func decode(t *testing.T, body string) jsonMap {
	t.Helper()
	var m jsonMap
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not a JSON object: %s", body)
	}
	return m
}

func (h *harness) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := h.conn.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (h *harness) seedUsers(t *testing.T) {
	t.Helper()
	h.exec(t, `INSERT INTO user (id, username, password_hash) VALUES (1, 'alice', 'x'), (2, 'bob', 'x')`)
}

// seedLibrary adds artist, album and the tracks I1..In (ids 1..n).
func (h *harness) seedLibrary(t *testing.T, n int) {
	t.Helper()
	h.exec(t, `INSERT INTO artist (id, name, normalized_name) VALUES (1, 'Queen', 'queen')`)
	h.exec(t, `INSERT INTO album (id, title, normalized_title, artist_id) VALUES (1, 'Opera', 'opera', 1)`)
	for i := 1; i <= n; i++ {
		h.exec(t, `INSERT INTO track (id, title, normalized_title, artist_id, album_id, file_path, isrc, duration, sample_rate, file_size)
			VALUES (?, ?, ?, 1, 1, ?, ?, 355000, 44100, 1234)`, i, fmt.Sprint("Song ", i), "song", fmt.Sprint("/sancho/library/", i, ".flac"), fmt.Sprint("I", i))
	}
}

func post(h *harness, path, body string) (int, jsonMap) {
	w := h.do("POST", path, body)
	var m jsonMap
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func jobsOf(m jsonMap) []jsonMap {
	var out []jsonMap
	for _, j := range m["jobs"].([]any) {
		out = append(out, j.(jsonMap))
	}
	return out
}

func errCodeOf(m jsonMap) string {
	e, _ := m["error"].(jsonMap)
	c, _ := e["code"].(string)
	return c
}

func TestV1PostDownloads(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	h.seedLibrary(t, 2)
	h.exec(t, `INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x')`)

	code, m := post(h, "/api/v1/downloads", `{"user":"alice","items":[{"id":"q1","isrc":"NEW1"},{"id":"q2","isrc":"I1"},{"id":"q3","isrc":"I2"}]}`)
	if code != 202 || m["batch_id"] == "" {
		t.Fatalf("%d %v", code, m)
	}
	jobs := jobsOf(m)
	if len(jobs) != 3 {
		t.Fatalf("jobs: %v", jobs)
	}
	// download for a new song, noop (success) for the one alice has, link for the one other users have.
	want := [][3]string{{"download", "queued", "NEW1"}, {"noop", "success", "I1"}, {"link", "queued", "I2"}}
	for i, w := range want {
		j := jobs[i]
		if j["action"] != w[0] || j["status"] != w[1] || j["isrc"] != w[2] || j["user"] != "alice" ||
			j["source"] != "qobuz" || j["quality"] != float64(2) || j["attempts"] != float64(0) || j["max_attempts"] != float64(3) ||
			j["batch_id"] != m["batch_id"] {
			t.Errorf("job %d: %v", i, j)
		}
		for _, k := range []string{"id", "source_track_id", "error_code", "error_message", "warning", "track_id", "created_at", "started_at", "finished_at", "updated_at"} {
			if _, ok := j[k]; !ok {
				t.Errorf("job %d lacks %s", i, k)
			}
		}
	}
	if jobs[1]["track_id"] != float64(1) || jobs[1]["finished_at"] == nil {
		t.Errorf("noop job: %v", jobs[1])
	}

	// Asking again returns the live jobs.
	_, again := post(h, "/api/v1/downloads", `{"user":"alice","quality":3,"items":[{"id":"q1","isrc":"NEW1"}]}`)
	if jobsOf(again)[0]["id"] != jobs[0]["id"] {
		t.Errorf("duplicate gave a new job: %v", again)
	}

	for name, c := range map[string]struct {
		body string
		code int
		err  string
	}{
		"unknown user":     {`{"user":"ghost","items":[{"id":"1","isrc":"A"}]}`, 404, "user_not_found"},
		"no user":          {`{"items":[{"id":"1","isrc":"A"}]}`, 400, "invalid_request"},
		"no items":         {`{"user":"alice","items":[]}`, 400, "invalid_request"},
		"bad source":       {`{"user":"alice","source":"tidal","items":[{"id":"1","isrc":"A"}]}`, 400, "invalid_request"},
		"qobuz quality 0":  {`{"user":"alice","quality":0,"items":[{"id":"1","isrc":"A"}]}`, 400, "invalid_request"},
		"qobuz quality 5":  {`{"user":"alice","quality":5,"items":[{"id":"1","isrc":"A"}]}`, 400, "invalid_request"},
		"deezer quality 3": {`{"user":"alice","source":"deezer","quality":3,"items":[{"id":"1","isrc":"A"}]}`, 400, "invalid_request"},
		"no isrc":          {`{"user":"alice","items":[{"id":"1"}]}`, 400, "invalid_request"},
		"unknown field":    {`{"user":"alice","items":[{"id":"1","isrc":"A"}],"x":1}`, 400, "invalid_request"},
		"broken json":      {`{"user":`, 400, "invalid_request"},
		"101 items":        {`{"user":"alice","items":[` + strings.TrimSuffix(strings.Repeat(`{"id":"1","isrc":"A"},`, 101), ",") + `]}`, 400, "invalid_request"},
	} {
		code, m := post(h, "/api/v1/downloads", c.body)
		if code != c.code || errCodeOf(m) != c.err {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}
	// 100 items fit; deezer accepts quality 0.
	items := make([]string, 100)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id":"b%d","isrc":"B%d"}`, i, i)
	}
	if code, m := post(h, "/api/v1/downloads", `{"user":"bob","source":"deezer","quality":0,"items":[`+strings.Join(items, ",")+`]}`); code != 202 || len(jobsOf(m)) != 100 {
		t.Errorf("100 items: %d", code)
	}
}

func TestV1ListGetRetryCancel(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	_, m := post(h, "/api/v1/downloads", `{"user":"alice","items":[{"id":"1","isrc":"A"},{"id":"2","isrc":"B"},{"id":"3","isrc":"C"}]}`)
	batch := m["batch_id"].(string)
	ids := []string{}
	for _, j := range jobsOf(m) {
		ids = append(ids, j["id"].(string))
	}
	post(h, "/api/v1/downloads", `{"user":"bob","items":[{"id":"1","isrc":"A"}]}`)

	// Pages by (created_at, id).
	var got []string
	path := "/api/v1/downloads?user=alice&limit=2"
	for i := 0; i < 5; i++ {
		w := h.do("GET", path, "")
		page := decode(t, w.Body.String())
		for _, j := range jobsOf(page) {
			got = append(got, j["id"].(string))
		}
		next, _ := page["next_cursor"].(string)
		if next == "" {
			break
		}
		path = "/api/v1/downloads?user=alice&limit=2&cursor=" + next
	}
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		t.Errorf("pages %v, want %v", got, ids)
	}
	if w := h.do("GET", "/api/v1/downloads?batch_id="+batch+"&status=queued", ""); len(jobsOf(decode(t, w.Body.String()))) != 3 {
		t.Errorf("batch filter: %s", w.Body)
	}
	if w := h.do("GET", "/api/v1/downloads?status=success", ""); len(jobsOf(decode(t, w.Body.String()))) != 0 {
		t.Errorf("status filter: %s", w.Body)
	}
	for _, p := range []string{"/api/v1/downloads?status=weird", "/api/v1/downloads?limit=0", "/api/v1/downloads?limit=x", "/api/v1/downloads?limit=201", "/api/v1/downloads?cursor=***"} {
		if w := h.do("GET", p, ""); w.Code != 400 || errCode(t, w) != "invalid_request" {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := h.do("GET", "/api/v1/downloads?user=ghost", ""); w.Code != 404 || errCode(t, w) != "user_not_found" {
		t.Errorf("ghost: %d %s", w.Code, w.Body)
	}

	// One job.
	if w := h.do("GET", "/api/v1/downloads/"+ids[0], ""); w.Code != 200 || decode(t, w.Body.String())["id"] != ids[0] {
		t.Errorf("get: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/v1/downloads/nope", ""); w.Code != 404 || errCode(t, w) != "not_found" {
		t.Errorf("get unknown: %d %s", w.Code, w.Body)
	}

	// Cancel (queued), twice, retry, cancel unknown.
	w := h.do("DELETE", "/api/v1/downloads/"+ids[0], "")
	if w.Code != 200 || decode(t, w.Body.String())["status"] != "canceled" {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w := h.do("DELETE", "/api/v1/downloads/"+ids[0], ""); w.Code != 409 || errCode(t, w) != "conflict" {
		t.Errorf("cancel twice: %d %s", w.Code, w.Body)
	}
	if w := h.do("DELETE", "/api/v1/downloads/nope", ""); w.Code != 404 {
		t.Errorf("cancel unknown: %d", w.Code)
	}
	h.exec(t, `UPDATE download_job SET attempts = 3, error_code = 'timeout', error_message = 'x', status = 'failed' WHERE id = ?`, ids[1])
	w = h.do("POST", "/api/v1/downloads/"+ids[1]+"/retry", "")
	j := decode(t, w.Body.String())
	if w.Code != 202 || j["status"] != "queued" || j["attempts"] != float64(0) || j["error_code"] != nil {
		t.Errorf("retry failed: %d %s", w.Code, w.Body)
	}
	w = h.do("POST", "/api/v1/downloads/"+ids[2]+"/retry", "") // queued: nothing to retry
	if w.Code != 409 || errCode(t, w) != "conflict" {
		t.Errorf("retry queued: %d %s", w.Code, w.Body)
	}
	if w := h.do("POST", "/api/v1/downloads/nope/retry", ""); w.Code != 404 {
		t.Errorf("retry unknown: %d", w.Code)
	}
	// Retrying a canceled job while a live one exists for the same song.
	post(h, "/api/v1/downloads", `{"user":"alice","items":[{"id":"1","isrc":"A"}]}`)
	if w := h.do("POST", "/api/v1/downloads/"+ids[0]+"/retry", ""); w.Code != 409 {
		t.Errorf("retry with a live duplicate: %d %s", w.Code, w.Body)
	}
}

func TestV1QueueAndPauseResumedByRefresh(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	w := h.do("GET", "/api/v1/queue", "")
	q := decode(t, w.Body.String())
	srcs, _ := q["sources"].([]any)
	if w.Code != 200 || len(srcs) != 2 || q["current"] != nil || q["queued"] != float64(0) {
		t.Fatalf("empty queue: %d %s", w.Code, w.Body)
	}
	if s := srcs[0].(jsonMap); s["source"] != "qobuz" || s["paused"] != false || s["reason"] != nil || s["queued"] != float64(0) {
		t.Errorf("qobuz: %v", s)
	}

	// The account stops working: the worker pauses qobuz and the job waits.
	h.broken.Store(true)
	h.do("POST", "/api/v1/accounts/qobuz/refresh", "") // the cache learns it
	_, m := post(h, "/api/v1/downloads", `{"user":"alice","items":[{"id":"1","isrc":"A"}]}`)
	id := jobsOf(m)[0]["id"].(string)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.queue.Run(ctx) }()
	defer func() { cancel(); <-done }()

	poll := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timeout: %s", what)
			}
		}
	}
	poll("pause", func() bool {
		q := decode(t, h.do("GET", "/api/v1/queue", "").Body.String())
		return q["sources"].([]any)[0].(jsonMap)["paused"] == true
	})
	q = decode(t, h.do("GET", "/api/v1/queue", "").Body.String())
	s := q["sources"].([]any)[0].(jsonMap)
	if s["reason"] != "login_failed" || s["queued"] != float64(1) || s["message"] == nil || s["since"] == nil || q["queued"] != float64(1) {
		t.Errorf("paused state: %v", s)
	}
	if j := decode(t, h.do("GET", "/api/v1/downloads/"+id, "").Body.String()); j["status"] != "queued" || j["attempts"] != float64(0) {
		t.Errorf("job must wait: %v", j)
	}

	// A refresh that gives ok resumes it (the worker then tries the job; the
	// test rip fails, which proves it started).
	h.broken.Store(false)
	if w := h.do("POST", "/api/v1/accounts/qobuz/refresh", ""); !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("refresh: %s", w.Body)
	}
	poll("resume", func() bool {
		j := decode(t, h.do("GET", "/api/v1/downloads/"+id, "").Body.String())
		return j["error_code"] == "internal" && j["attempts"] == float64(1)
	})
	q = decode(t, h.do("GET", "/api/v1/queue", "").Body.String())
	if q["sources"].([]any)[0].(jsonMap)["paused"] != false {
		t.Errorf("still paused: %v", q)
	}
}

func TestV1LibraryCheck(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	h.seedLibrary(t, 2)
	h.exec(t, `INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x'), (2, 2, 'x')`)
	post(h, "/api/v1/downloads", `{"user":"alice","items":[{"id":"9","isrc":"WANTED"}]}`)

	code, m := post(h, "/api/v1/library/check", `{"user":"alice","isrcs":["I1","I2","WANTED","NOPE"]}`)
	if code != 200 || m["user"] != "alice" {
		t.Fatalf("%d %v", code, m)
	}
	res := m["results"].([]any)
	want := []struct {
		state string
		track any
	}{{"owned", float64(1)}, {"in_library", float64(2)}, {"queued", nil}, {"missing", nil}}
	for i, w := range want {
		r := res[i].(jsonMap)
		if r["state"] != w.state || r["track_id"] != w.track {
			t.Errorf("%d: %v", i, r)
		}
	}
	for name, c := range map[string]struct {
		body string
		code int
	}{
		"unknown user": {`{"user":"ghost","isrcs":["A"]}`, 404},
		"no user":      {`{"isrcs":["A"]}`, 400},
		"no isrcs":     {`{"user":"alice","isrcs":[]}`, 400},
		"501 isrcs":    {`{"user":"alice","isrcs":[` + strings.TrimSuffix(strings.Repeat(`"A",`, 501), ",") + `]}`, 400},
		"extra field":  {`{"user":"alice","isrcs":["A"],"x":1}`, 400},
	} {
		if code, _ := post(h, "/api/v1/library/check", c.body); code != c.code {
			t.Errorf("%s: %d", name, code)
		}
	}
}

func TestV1UserTracksCleanJSON(t *testing.T) {
	h := newHarness(t, "", false)
	h.seedUsers(t)
	h.seedLibrary(t, 3)
	h.exec(t, `INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x'), (1, 2, 'x'), (1, 3, 'x')`)

	w := h.do("GET", "/api/v1/users/alice/tracks?limit=2", "")
	m := decode(t, w.Body.String())
	tracks := m["tracks"].([]any)
	if w.Code != 200 || len(tracks) != 2 || m["user"] != "alice" || m["next_cursor"] == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	tr := tracks[0].(jsonMap)
	if tr["id"] != float64(1) || tr["title"] != "Song 1" || tr["artist"] != "Queen" || tr["album"] != "Opera" || tr["isrc"] != "I1" ||
		tr["duration_ms"] != float64(355000) || tr["sample_rate"] != float64(44100) || tr["file_size"] != float64(1234) ||
		tr["bitrate"] != nil || tr["channels"] != nil || tr["linked_at"] == nil {
		t.Errorf("track: %v", tr)
	}
	// No {String, Valid} objects anywhere.
	if strings.Contains(w.Body.String(), `"Valid"`) {
		t.Errorf("sql.Null types leaked: %s", w.Body)
	}
	w = h.do("GET", "/api/v1/users/alice/tracks?limit=2&cursor="+m["next_cursor"].(string), "")
	m = decode(t, w.Body.String())
	if len(m["tracks"].([]any)) != 1 || m["next_cursor"] != nil {
		t.Errorf("last page: %s", w.Body)
	}
	if w := h.do("GET", "/api/v1/users/ghost/tracks", ""); w.Code != 404 || errCode(t, w) != "user_not_found" {
		t.Errorf("ghost: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/v1/users/bob/tracks", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"tracks":[]`) {
		t.Errorf("bob: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/v1/users/alice/tracks?limit=501", ""); w.Code != 400 {
		t.Errorf("limit: %d", w.Code)
	}
	// The legacy route keeps its own shape.
	if w := h.do("GET", "/api/users/alice/tracks", ""); !strings.Contains(w.Body.String(), `"String":"Queen"`) {
		t.Errorf("legacy user tracks changed: %s", w.Body)
	}
}

func TestNewRoutesNeedTheKey(t *testing.T) {
	h := newHarness(t, apiKey, false)
	for _, c := range [][2]string{{"POST", "/api/v1/downloads"}, {"GET", "/api/v1/downloads"}, {"GET", "/api/v1/downloads/x"},
		{"POST", "/api/v1/downloads/x/retry"}, {"DELETE", "/api/v1/downloads/x"}, {"GET", "/api/v1/queue"},
		{"POST", "/api/v1/library/check"}, {"GET", "/api/v1/users/alice/tracks"}} {
		if w := h.do(c[0], c[1], ""); w.Code != 401 || errCode(t, w) != "unauthorized" {
			t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
	}
	if w := h.do("GET", "/api/v1/queue", "", "Authorization", "Bearer "+apiKey); w.Code != 200 {
		t.Errorf("with key: %d", w.Code)
	}
}

// The legacy download routes keep their answers while going through the queue.
func TestLegacyDownloadRoutesKeepTheirShape(t *testing.T) {
	h := newHarnessOpt(t, "", true, true)
	h.seedUsers(t)
	h.seedLibrary(t, 2)
	h.exec(t, `INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x')`)
	keys := func(m jsonMap) string {
		var k []string
		for key := range m {
			k = append(k, key)
		}
		return strings.Join(sortStrings(k), ",")
	}

	// Already in the account.
	code, m := post(h, "/api/downloads", `{"id":"1","isrc":"I1","user":"alice","quality":4}`)
	if code != 200 || m["status"] != "exists" || m["message"] != "The song is already in your account." || keys(m) != "downloadId,message,status" {
		t.Errorf("exists: %d %v", code, m)
	}
	// In the library, not linked yet.
	code, m = post(h, "/api/downloads", `{"id":"2","isrc":"I2","user":"alice","quality":2}`)
	if code != 202 || m["status"] != "linking" || m["message"] != "The song was already downloaded. Linking to your account." || keys(m) != "downloadId,message,status" {
		t.Errorf("linking: %d %v", code, m)
	}
	// Not in the library: a job in the queue, reported as downloading.
	code, m = post(h, "/api/downloads", `{"id":"3","isrc":"NEW","user":"alice","quality":2}`)
	if code != 202 || m["status"] != "downloading" || m["message"] != "Download has started. You can track it with the download ID." || keys(m) != "downloadId,message,status" {
		t.Fatalf("downloading: %d %v", code, m)
	}
	id := m["downloadId"].(string)
	st := decode(t, h.do("GET", "/api/downloads/"+id+"/status", "").Body.String())
	if st["status"] != "downloading" || st["downloadId"] != id || keys(st) != "downloadId,status" {
		t.Errorf("status of a queued job: %v", st)
	}
	// Failed: error and code as before. And it does not expire.
	h.exec(t, `UPDATE download_job SET status = 'failed', error_code = 'not_available', error_message = 'no está' WHERE id = ?`, id)
	h.exec(t, `UPDATE download_job SET created_at = '2020-01-01 00:00:00+00:00' WHERE id = ?`, id)
	st = decode(t, h.do("GET", "/api/downloads/"+id+"/status", "").Body.String())
	if st["status"] != "failed" || st["error"] != "no está" || st["code"] != "not_available" || keys(st) != "code,downloadId,error,status" {
		t.Errorf("failed status: %v", st)
	}
	// Canceled from the new API.
	_, m = post(h, "/api/downloads", `{"id":"4","isrc":"NEW4","user":"alice","quality":2}`)
	id = m["downloadId"].(string)
	h.do("DELETE", "/api/v1/downloads/"+id, "")
	if st := decode(t, h.do("GET", "/api/downloads/"+id+"/status", "").Body.String()); st["status"] != "canceled" {
		t.Errorf("canceled: %v", st)
	}
	// Unknown ids answer as before.
	if st := decode(t, h.do("GET", "/api/downloads/zzz/status", "").Body.String()); st["status"] != "" || st["downloadId"] != "zzz" {
		t.Errorf("unknown: %v", st)
	}
	// An unknown user is still an error of the legacy shape.
	w := h.do("POST", "/api/downloads", `{"id":"5","isrc":"NEW5","user":"ghost","quality":2}`)
	e := decode(t, w.Body.String())
	if w.Code != 500 || e["error"] != "Failed to start download" || e["code"] != "user_not_found" {
		t.Errorf("unknown user: %d %v", w.Code, e)
	}
}

func sortStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}
