package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alejandro-bustamante/sancho/server/internal/api"
	"github.com/alejandro-bustamante/sancho/server/internal/api/controller"
	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/alejandro-bustamante/sancho/server/internal/service"
	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

// Fake values, only used by tests.
const (
	apiKey   = "TESTAPIKEY-01"
	oldToken = "TESTOLDTOKENabc"
	newToken = "TESTNEWTOKENxyz"
	newUser  = "TESTNEWUSER77"
)

type fakeRip struct {
	searchErr  error
	results    []model.TrackResult
	downloadQ  []int64
	downloadEr error
	gotSource  string
}

func (f *fakeRip) EnsureTrackForUser(ctx context.Context, songID, user, isrc string, q int64) (*model.DownloadResult, error) {
	f.downloadQ = append(f.downloadQ, q)
	if f.downloadEr != nil {
		return nil, f.downloadEr
	}
	return &model.DownloadResult{ID: "dl1", Action: model.ActionDownloading}, nil
}
func (f *fakeRip) Search(ctx context.Context, source, query string, limit int) ([]model.TrackResult, error) {
	f.gotSource = source
	return f.results, f.searchErr
}
func (f *fakeRip) GetDownloadStatus(string) (model.DownloadStatus, string) {
	return model.StatusFailed, "boom"
}
func (f *fakeRip) GetDownloadErrorCode(string) string          { return "not_available" }
func (f *fakeRip) GetDeezerTrackSample(string) (string, error) { return "", errors.New("x") }

type harness struct {
	broken  *atomic.Bool // makes the fake Qobuz refuse every key
	queue   *service.Queue
	router  *gin.Engine
	conn    *sql.DB
	queries *db.Queries
	rip     *fakeRip
	qobuz   *httptest.Server
	dir     string
	front   string
	logs    *bytes.Buffer
}

func newHarness(t *testing.T, apiKeyValue string, web bool) *harness {
	t.Helper()
	return newHarnessOpt(t, apiKeyValue, web, false)
}

// noRip stands for rip in tests that never run the worker.
type noRip struct{}

func (noRip) Run(ctx context.Context, args ...string) (service.RipResult, error) {
	return service.RipResult{}, errors.New("rip must not run in this test")
}

// newHarnessOpt builds the server over a real database. With real set, the
// legacy routes use the real service and queue instead of the fake rip.
func newHarnessOpt(t *testing.T, apiKeyValue string, web bool, real bool) *harness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()

	conn, err := sql.Open("sqlite3", filepath.Join(dir, "database.sancho")+"?_synchronous=OFF") // no fsync: faster tests
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	files, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no migrations found")
	}
	for _, f := range files {
		sqlText, _ := os.ReadFile(f)
		if _, err := conn.Exec(string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	queries := db.New(conn)

	// Fake Qobuz: the old token and the new one are accepted, "bad" is not.
	var broken atomic.Bool
	qobuz := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Query().Get("user_auth_token") {
		case oldToken, newToken:
			w.Write([]byte(`{"user":{"credential":{"label":"Studio","parameters":{"hires_streaming":true}}}}`))
		case "TESTUNAVAILABLE":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(qobuz.Close)

	cfg := config.Config{
		Source: "qobuz", APIKey: apiKeyValue, WebEnabled: web,
		QobuzUserID: "TESTUSER1", QobuzToken: oldToken, QobuzAppID: "TESTAPP1",
	}
	red := redact.New(cfg.Secrets()...)
	rc := &service.RipConfig{Path: filepath.Join(dir, "none.toml"), Redactor: red}
	store := service.NewCredentialStore(filepath.Join(dir, "credentials.json"), cfg, rc, red)
	accounts := service.NewAccountService(store, red)
	accounts.QobuzBase = qobuz.URL

	fm := service.NewFileManager(conn, queries)
	idx := service.NewIndexer(queries, fm)
	rip := &fakeRip{}
	streamrip := service.NewStreamrip(idx, fm, queries, cfg, rc, store, accounts, red)
	streamrip.SetRunner(noRip{})
	queue := service.NewQueue(queries, streamrip, idx, fm, accounts, store, red)
	var legacy controller.Streamrip = rip
	if real {
		legacy = streamrip
	}
	front := filepath.Join(dir, "web")
	os.MkdirAll(front, 0o755)
	os.WriteFile(filepath.Join(front, "index.html"), []byte("<html>INDEX</html>"), 0o644)
	lib := filepath.Join(dir, "library")
	os.MkdirAll(lib, 0o755)
	os.WriteFile(filepath.Join(lib, "cover.jpg"), []byte("img"), 0o644)

	router := gin.New()
	api.RegisterRoutes(router, api.Options{APIKey: apiKeyValue, WebEnabled: web, LibraryPath: lib, FrontendPath: front}, api.Handlers{
		Proxy:   controller.NewProxyCORSHandler(),
		Music:   controller.NewMusicHandler(legacy, idx, fm),
		Library: controller.NewLibraryHandler(queries, idx, fm, service.NewThumbnailService(queries)),
		User:    controller.NewUserHandler(queries),
		V1:      controller.NewV1Handler(legacy, accounts, queue, cfg.Source, apiKeyValue != "", "test"),
	})

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &harness{broken: &broken, queue: queue, router: router, conn: conn, queries: queries, rip: rip, qobuz: qobuz, dir: dir, front: front, logs: &logs}
}

func (h *harness) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("not v1 error JSON: %s", w.Body.String())
	}
	return b.Error.Code
}

func TestAPIKeyOnNewAndLegacyRoutes(t *testing.T) {
	h := newHarness(t, apiKey, true)
	auth := "Authorization"
	bearer := "Bearer " + apiKey

	if w := h.do("GET", "/api/v1/health", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Errorf("health must be open: %d %s", w.Code, w.Body)
	}
	for _, p := range []string{"/api/v1/accounts", "/api/v1/search?q=x", "/api/v1/openapi.yaml"} {
		w := h.do("GET", p, "")
		if w.Code != 401 || errCode(t, w) != "unauthorized" {
			t.Errorf("%s without key: %d %s", p, w.Code, w.Body)
		}
	}
	// Legacy routes and library files are protected too, keeping "error" as a string.
	for _, p := range []string{"/api/tracks", "/api/users/alice/tracks", "/api/search?q=x", "/library/cover.jpg"} {
		w := h.do("GET", p, "")
		var b map[string]any
		json.Unmarshal(w.Body.Bytes(), &b)
		if w.Code != 401 || b["code"] != "unauthorized" {
			t.Errorf("%s without key: %d %s", p, w.Code, w.Body)
		}
		if _, ok := b["error"].(string); !ok {
			t.Errorf("%s: legacy error must stay a string: %s", p, w.Body)
		}
	}
	if w := h.do("DELETE", "/api/users/alice/tracks/1", ""); w.Code != 401 {
		t.Errorf("legacy delete without key: %d", w.Code)
	}
	for _, hd := range [][]string{{auth, bearer}, {"X-API-Key", apiKey}, {auth, "bearer " + apiKey}} {
		if w := h.do("GET", "/api/tracks", "", hd...); w.Code != 200 {
			t.Errorf("valid key %v: %d", hd, w.Code)
		}
		if w := h.do("GET", "/library/cover.jpg", "", hd...); w.Code != 200 {
			t.Errorf("library with key: %d", w.Code)
		}
	}
	for _, hd := range [][]string{{auth, "Bearer wrong"}, {"X-API-Key", apiKey + "x"}, {auth, "Bearer "}, {auth, apiKey}} {
		if w := h.do("GET", "/api/tracks", "", hd...); w.Code != 401 {
			t.Errorf("invalid key %v: %d", hd, w.Code)
		}
	}
	if w := h.do("OPTIONS", "/api/v1/accounts", ""); w.Code != 204 {
		t.Errorf("OPTIONS must not need the key: %d", w.Code)
	}
}

func TestNoKeyConfiguredEverythingStaysOpen(t *testing.T) {
	h := newHarness(t, "", true)
	for _, p := range []string{"/api/tracks", "/api/v1/accounts", "/api/v1/health", "/library/cover.jpg"} {
		if w := h.do("GET", p, ""); w.Code != 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

func TestWebOff(t *testing.T) {
	h := newHarness(t, "", false)
	for _, c := range [][2]string{{"GET", "/"}, {"GET", "/some/page"}, {"GET", "/_app/x.js"}, {"GET", "/favicon.ico"},
		{"GET", "/api/proxy?url=http://x"}, {"POST", "/api/index"}, {"GET", "/api/v1/nothing"}, {"GET", "/api/nothing"}} {
		w := h.do(c[0], c[1], "")
		if w.Code != 404 || errCode(t, w) != "not_found" || strings.Contains(w.Body.String(), "INDEX") {
			t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Errorf("%s: not JSON", c[1])
		}
	}
	// The API itself keeps working.
	if w := h.do("GET", "/api/v1/health", ""); w.Code != 200 {
		t.Errorf("health: %d", w.Code)
	}
}

func TestWebOnKeepsLegacyBehaviour(t *testing.T) {
	h := newHarness(t, "", true)
	if w := h.do("GET", "/some/page", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "INDEX") {
		t.Errorf("SPA fallback: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/nothing", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "INDEX") {
		t.Errorf("old unknown /api route must behave as before: %d", w.Code)
	}
	if w := h.do("GET", "/api/v1/nothing", ""); w.Code != 404 || errCode(t, w) != "not_found" {
		t.Errorf("unknown v1 route must be JSON 404: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "/api/proxy", ""); w.Code != 400 {
		t.Errorf("proxy must stay registered: %d", w.Code)
	}
}

func TestOpenAPIServed(t *testing.T) {
	h := newHarness(t, "", false)
	w := h.do("GET", "/api/v1/openapi.yaml", "")
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	for _, p := range []string{"/api/v1/health", "/api/v1/accounts:", "/api/v1/accounts/{source}:", "/api/v1/accounts/{source}/refresh:",
		"/api/v1/accounts/{source}/credentials:", "/api/v1/search:", "/api/v1/downloads:", "/api/v1/downloads/{id}:", "/api/v1/downloads/{id}/retry:", "/api/v1/queue:",
		"/api/v1/library/check:", "/api/v1/users/{user}/tracks:", "/api/search:", "/api/downloads:", "/api/tracks:"} {
		if !strings.Contains(body, p) {
			t.Errorf("openapi.yaml lacks %s", p)
		}
	}
}

func TestAccountsEndpoints(t *testing.T) {
	h := newHarness(t, apiKey, true)
	ak := []string{"Authorization", "Bearer " + apiKey}

	w := h.do("GET", "/api/v1/accounts", "", ak...)
	var list struct {
		Accounts []model.Account `json:"accounts"`
	}
	json.Unmarshal(w.Body.Bytes(), &list)
	if w.Code != 200 || len(list.Accounts) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if a := list.Accounts[0]; a.Source != "qobuz" || a.Status != "ok" || !a.CanDownload || a.CredentialsSource != "env" {
		t.Errorf("qobuz: %+v", a)
	}
	if a := list.Accounts[1]; a.Source != "deezer" || a.Status != "not_configured" || a.CanDownload || a.CredentialsSource != "none" {
		t.Errorf("deezer: %+v", a)
	}
	if w := h.do("GET", "/api/v1/accounts/tidal", "", ak...); w.Code != 404 {
		t.Errorf("unknown source: %d", w.Code)
	}
	if w := h.do("POST", "/api/v1/accounts/qobuz/refresh", "", ak...); w.Code != 200 {
		t.Errorf("refresh: %d", w.Code)
	}
}

func TestCredentialsNeedAnAPIKey(t *testing.T) {
	h := newHarness(t, "", true)
	body := `{"user_id":"` + newUser + `","token":"` + newToken + `"}`
	w := h.do("PUT", "/api/v1/accounts/qobuz/credentials", body)
	if w.Code != 403 || errCode(t, w) != "api_key_required" {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if w := h.do("DELETE", "/api/v1/accounts/qobuz/credentials", ""); w.Code != 403 || errCode(t, w) != "api_key_required" {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "credentials.json")); err == nil {
		t.Error("nothing may be saved")
	}
}

func TestCredentialsFlowOverHTTP(t *testing.T) {
	h := newHarness(t, apiKey, true)
	ak := []string{"Authorization", "Bearer " + apiKey}
	path := "/api/v1/accounts/qobuz/credentials"

	// Good key: replaces.
	w := h.do("PUT", path, `{"user_id":"`+newUser+`","token":"`+newToken+`"}`, ak...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"credentials_source":"saved"`) {
		t.Fatalf("good PUT: %d %s", w.Code, w.Body)
	}
	// Bad key: 422, previous (the one just saved) stays.
	w = h.do("PUT", path, `{"user_id":"TESTBADUSER","token":"TESTBADTOKEN"}`, ak...)
	if w.Code != 422 || errCode(t, w) != "login_failed" {
		t.Fatalf("bad PUT: %d %s", w.Code, w.Body)
	}
	if g := h.do("GET", "/api/v1/accounts/qobuz?refresh=true", "", ak...); !strings.Contains(g.Body.String(), `"credentials_source":"saved"`) || !strings.Contains(g.Body.String(), `"status":"ok"`) {
		t.Errorf("previous credentials must stay: %s", g.Body)
	}
	// Service down: 503.
	w = h.do("PUT", path, `{"user_id":"TESTUNAVUSER","token":"TESTUNAVAILABLE"}`, ak...)
	if w.Code != 503 || errCode(t, w) != "unavailable" {
		t.Fatalf("unavailable PUT: %d %s", w.Code, w.Body)
	}
	// Delete: back to the environment.
	w = h.do("DELETE", path, "", ak...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"credentials_source":"env"`) {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}

	// Body problems: no echo of the content, right codes.
	secretBody := `{"user_id":"TESTLEAKUSER","token":"TESTLEAKTOKEN","unknown":"TESTLEAKEXTRA"}`
	w = h.do("PUT", path, secretBody, ak...)
	if w.Code != 400 || errCode(t, w) != "invalid_request" {
		t.Errorf("unknown field: %d %s", w.Code, w.Body)
	}
	w = h.do("PUT", path, `{"user_id":"TESTLEAKUSER"`, ak...)
	if w.Code != 400 {
		t.Errorf("broken JSON: %d", w.Code)
	}
	w = h.do("PUT", path, `{"user_id":"u","token":"a\nb"}`, ak...)
	if w.Code != 400 {
		t.Errorf("newline: %d %s", w.Code, w.Body)
	}
	w = h.do("PUT", path, `{"user_id":"u","token":"`+strings.Repeat("x", 20<<10)+`"}`, ak...)
	if w.Code != 413 {
		t.Errorf("too big: %d", w.Code)
	}
	w2 := h.do("PUT", path, secretBody, ak...)
	if l := firstContained(w2.Body.String()+h.logs.String(), "TESTLEAKUSER", "TESTLEAKTOKEN", "TESTLEAKEXTRA"); l != "" {
		t.Errorf("leak %q", l)
	}

	// No response and no log may contain a credential value.
	all := h.logs.String()
	if l := firstContained(all, newToken, newUser, oldToken, "TESTBADTOKEN", "TESTUNAVAILABLE", h.qobuz.URL); l != "" {
		t.Errorf("log leaks %q:\n%s", l, all)
	}
}

func firstContained(s string, subs ...string) string {
	for _, v := range subs {
		if strings.Contains(s, v) {
			return v
		}
	}
	return ""
}

func TestV1Search(t *testing.T) {
	h := newHarness(t, "", true)
	isrc := "I1"
	h.rip.results = []model.TrackResult{{Source: "qobuz", ID: "1", Title: "T", ISRC: &isrc}}
	w := h.do("GET", "/api/v1/search?q=queen&limit=5", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"max_quality":null`) || !strings.Contains(w.Body.String(), `"count":1`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if h.rip.gotSource != "qobuz" {
		t.Errorf("default source = %q", h.rip.gotSource)
	}
	h.do("GET", "/api/v1/search?q=queen&source=deezer", "")
	if h.rip.gotSource != "deezer" {
		t.Errorf("source not passed")
	}
	for _, p := range []string{"/api/v1/search", "/api/v1/search?q=x&limit=0", "/api/v1/search?q=x&limit=51", "/api/v1/search?q=x&limit=a", "/api/v1/search?q=x&source=tidal"} {
		if w := h.do("GET", p, ""); w.Code != 400 || errCode(t, w) != "invalid_request" {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	h.rip.searchErr = apierr.New(apierr.NoSubscription, "sin plan")
	if w := h.do("GET", "/api/v1/search?q=x", ""); w.Code != 402 || errCode(t, w) != "no_subscription" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestLegacySearchAndDownload(t *testing.T) {
	h := newHarness(t, "", true)
	img, isrc := "http://i/s.jpg", "I1"
	h.rip.results = []model.TrackResult{{Source: "qobuz", ID: "99", Title: "T", Artist: "A", Album: "B", Duration: 5, Image: &img, ISRC: &isrc}}
	w := h.do("GET", "/api/search?q=x", "")
	var ok struct {
		Message string                   `json:"message"`
		Results []map[string]interface{} `json:"results"`
	}
	json.Unmarshal(w.Body.Bytes(), &ok)
	if w.Code != 200 || ok.Message != "Búsqueda completada" || len(ok.Results) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	keys := []string{}
	for k := range ok.Results[0] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "album,artist,duration,image,isrc,source,title,track_id" {
		t.Errorf("legacy result fields changed: %v", keys)
	}

	h.rip.searchErr = apierr.New(apierr.NoSubscription, "La cuenta no tiene plan")
	w = h.do("GET", "/api/search?q=x", "")
	var bad map[string]any
	json.Unmarshal(w.Body.Bytes(), &bad)
	if w.Code != 400 || bad["error"] != "Failed to search the track" || bad["details"] != "La cuenta no tiene plan" || bad["code"] != "no_subscription" {
		t.Errorf("legacy failed search: %d %s", w.Code, w.Body)
	}

	// The quality of the legacy download is always 2, whatever the client sends.
	body := `{"id":"1","isrc":"I","user":"u","quality":4}`
	if w := h.do("POST", "/api/downloads", body); w.Code != 202 {
		t.Errorf("download: %d %s", w.Code, w.Body)
	}
	if len(h.rip.downloadQ) != 1 || h.rip.downloadQ[0] != 2 {
		t.Errorf("legacy quality = %v, want [2]", h.rip.downloadQ)
	}
	h.rip.downloadEr = apierr.New(apierr.NoSubscription, "sin plan")
	w = h.do("POST", "/api/downloads", body)
	json.Unmarshal(w.Body.Bytes(), &bad)
	if w.Code != 500 || bad["error"] != "Failed to start download" || bad["code"] != "no_subscription" {
		t.Errorf("legacy failed download: %d %s", w.Code, w.Body)
	}
	w = h.do("GET", "/api/downloads/dl1/status", "")
	if !strings.Contains(w.Body.String(), `"error":"boom"`) || !strings.Contains(w.Body.String(), `"code":"not_available"`) {
		t.Errorf("status: %s", w.Body)
	}
}

// ---- Compatibility of the routes HomeOS uses ----

func seed(t *testing.T, h *harness, root string) {
	t.Helper()
	exec := func(q string, a ...any) {
		if _, err := h.conn.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user (id, username, password_hash) VALUES (1, 'alice', 'x')`)
	exec(`INSERT INTO artist (id, name, normalized_name) VALUES (1, 'Queen', 'queen')`)
	exec(`INSERT INTO album (id, title, normalized_title, artist_id) VALUES (1, 'Opera', 'opera', 1)`)
	file := filepath.Join(root, "library", "Queen", "Opera", "01. Song - Queen.flac")
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, []byte("audio"), 0o644)
	exec(`INSERT INTO track (id, title, normalized_title, artist_id, album_id, duration, track_number, file_path, isrc) VALUES (1, 'Song', 'song', 1, 1, 355000, 1, ?, 'ISRC1')`, file)
	link := filepath.Join(root, "alice_library", "Queen", "Opera", "01. Song - Queen.flac")
	os.MkdirAll(filepath.Dir(link), 0o755)
	// A plain file stands in for the symlink: DeleteTrackForUser only removes
	// the path, and creating symlinks needs privileges on Windows.
	os.WriteFile(link, []byte("link"), 0o644)
	exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 1, 'x')`)
}

func keysOf(m map[string]any) string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return strings.Join(k, ",")
}

func TestCompatLibraryRoutes(t *testing.T) {
	h := newHarness(t, "", true)
	root := t.TempDir()
	old := config.SanchoPath
	config.SanchoPath = root
	t.Cleanup(func() { config.SanchoPath = old })
	seed(t, h, root)

	// GET /api/tracks: the raw track rows, sql.Null* types included.
	w := h.do("GET", "/api/tracks", "")
	var tracks []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &tracks); err != nil || w.Code != 200 || len(tracks) != 1 {
		t.Fatalf("/api/tracks: %d %s", w.Code, w.Body)
	}
	if got := keysOf(tracks[0]); got != "album_id,artist_id,bitrate,channels,composer,created_at,disc_number,duration,file_path,file_size,id,isrc,normalized_title,sample_rate,title,track_number" {
		t.Errorf("track fields changed: %s", got)
	}
	if isrc, _ := tracks[0]["isrc"].(map[string]any); isrc["String"] != "ISRC1" || isrc["Valid"] != true {
		t.Errorf("isrc shape changed: %v", tracks[0]["isrc"])
	}
	if tracks[0]["title"] != "Song" || tracks[0]["id"] != float64(1) {
		t.Errorf("values: %v", tracks[0])
	}

	// GET /api/users/{u}/tracks
	w = h.do("GET", "/api/users/alice/tracks", "")
	var ut []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &ut); err != nil || w.Code != 200 || len(ut) != 1 {
		t.Fatalf("user tracks: %d %s", w.Code, w.Body)
	}
	if got := keysOf(ut[0]); got != "album,album_art_path,artist,duration,id,title" {
		t.Errorf("user track fields changed: %s", got)
	}
	artist, _ := ut[0]["artist"].(map[string]any)
	album, _ := ut[0]["album"].(map[string]any)
	if artist["String"] != "Queen" || album["String"] != "Opera" {
		t.Errorf("values: %v", ut[0])
	}
	if w := h.do("GET", "/api/users/nobody/tracks", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("unknown user must give []: %d %s", w.Code, w.Body)
	}

	// DELETE /api/users/{u}/tracks/{id}
	w = h.do("DELETE", "/api/users/alice/tracks/abc", "")
	if w.Code != 400 || w.Body.String() != `{"error":" invalid song ID"}` {
		t.Errorf("bad id: %d %s", w.Code, w.Body)
	}
	w = h.do("DELETE", "/api/users/nobody/tracks/1", "")
	var e map[string]any
	json.Unmarshal(w.Body.Bytes(), &e)
	if w.Code != 500 || e["error"] != "No se pudo eliminar la canción" || e["details"] == nil {
		t.Errorf("unknown user: %d %s", w.Code, w.Body)
	}
	w = h.do("DELETE", "/api/users/alice/tracks/1", "")
	if w.Code != 200 || w.Body.String() != `{"message":"Canción eliminada de la librería correctamente"}` {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	var n int
	h.conn.QueryRow(`SELECT COUNT(*) FROM track`).Scan(&n)
	if n != 0 {
		t.Errorf("track must be removed when nobody else has it")
	}
	if w := h.do("GET", "/api/users/alice/tracks", ""); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("after delete: %s", w.Body)
	}
}
