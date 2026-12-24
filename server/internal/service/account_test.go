package service

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/pelletier/go-toml/v2"
)

const qobuzOK = `{"user":{"credential":{"label":"Studio Premier","parameters":{"lossless_streaming":true,"hires_streaming":true}},"subscription":{"end_date":"2027-01-31"}}}`

// qobuzServer answers by token: tokens maps a token to an HTTP status, and a
// 200 body is qobuzOK unless body is set.
type qobuzServer struct {
	*httptest.Server
	mu     sync.Mutex
	tokens map[string]int
	body   string
	calls  int32
	appHdr string
}

func newQobuzServer(tokens map[string]int) *qobuzServer {
	q := &qobuzServer{tokens: tokens}
	q.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&q.calls, 1)
		q.mu.Lock()
		defer q.mu.Unlock()
		q.appHdr = r.Header.Get("X-App-Id")
		st, ok := q.tokens[r.URL.Query().Get("user_auth_token")]
		if !ok {
			st = http.StatusUnauthorized
		}
		w.WriteHeader(st)
		if st == 200 {
			if q.body != "" {
				w.Write([]byte(q.body))
			} else {
				w.Write([]byte(qobuzOK))
			}
		}
	}))
	return q
}

func (q *qobuzServer) set(token string, status int) {
	q.mu.Lock()
	q.tokens[token] = status
	q.mu.Unlock()
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestQobuzStatuses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
		max    int
	}{
		{"ok", 200, "", "ok", 4},
		{"lossless only", 200, `{"user":{"credential":{"label":"Std","parameters":{"lossless_streaming":true,"hires_streaming":false}}}}`, "ok", 2},
		{"empty object", 200, `{"user":{"credential":{"parameters":{}}}}`, "no_subscription", 0},
		{"null", 200, `{"user":{"credential":{"parameters":null}}}`, "no_subscription", 0},
		{"false", 200, `{"user":{"credential":{"parameters":false}}}`, "no_subscription", 0},
		{"missing", 200, `{"user":{"credential":{}}}`, "no_subscription", 0},
		{"login", 401, "", "login_failed", 0},
		{"app id", 400, "", "bad_app_credentials", 0},
		{"server error", 500, "", "unavailable", 0},
		{"rate limit", 429, "", "unavailable", 0},
		{"garbage", 200, "<html>", "unavailable", 0},
		{"no user", 200, `{"hello":1}`, "unavailable", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := newQobuzServer(map[string]int{tToken: c.status})
			defer srv.Close()
			srv.body = c.body
			e := newEnv(t, envCfg())
			e.acc.QobuzBase = srv.URL
			acc := e.acc.Get(context.Background(), "qobuz", false)
			if acc.Status != c.want {
				t.Fatalf("status %s, want %s", acc.Status, c.want)
			}
			if acc.CanDownload != (c.want == "ok") || acc.CanSearch != acc.CanDownload {
				t.Errorf("can_* wrong for %s", acc.Status)
			}
			if c.want == "ok" && (acc.MaxQuality == nil || *acc.MaxQuality != c.max) {
				t.Errorf("max_quality %v", acc.MaxQuality)
			}
			if acc.CredentialsSource != model.CredsEnv || acc.Message == "" {
				t.Errorf("credentials_source/message: %+v", acc)
			}
			if srv.appHdr != tApp {
				t.Errorf("X-App-Id header = %q", srv.appHdr)
			}
		})
	}
}

func TestQobuzPlanAndEnd(t *testing.T) {
	srv := newQobuzServer(map[string]int{tToken: 200})
	defer srv.Close()
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = srv.URL
	acc := e.acc.Get(context.Background(), "qobuz", false)
	if acc.Plan == nil || *acc.Plan != "Studio Premier" || acc.SubscriptionEndsAt == nil || *acc.SubscriptionEndsAt != "2027-01-31" {
		t.Errorf("%+v", acc)
	}
}

func TestNetworkErrorIsUnavailableAndLeaksNothing(t *testing.T) {
	buf := captureLog(t)
	srv := newQobuzServer(map[string]int{tToken: 200})
	url := srv.URL
	srv.Close() // connection refused
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = url
	acc := e.acc.Get(context.Background(), "qobuz", false)
	raw, _ := json.Marshal(acc)
	if acc.Status != "unavailable" {
		t.Fatalf("status %s", acc.Status)
	}
	if l := contains(buf.String()+string(raw), tToken, tUser, url, "127.0.0.1"); l != "" {
		t.Errorf("leak %q in %s / %s", l, buf.String(), raw)
	}
}

func TestNotConfigured(t *testing.T) {
	cfg := config.Config{Source: "qobuz"}
	e := newEnv(t, cfg)
	for _, s := range []string{"qobuz", "deezer"} {
		acc := e.acc.Get(context.Background(), s, false)
		if acc.Status != "not_configured" || acc.CredentialsSource != model.CredsNone || acc.CanDownload {
			t.Errorf("%s: %+v", s, acc)
		}
	}
}

func deezerServer(t *testing.T, body string, status int) (*httptest.Server, *string) {
	var cookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("arl"); err == nil {
			cookie = c.Value
		}
		if r.URL.Query().Get("method") != "deezer.getUserData" {
			t.Errorf("unexpected query %s", r.URL.RawQuery)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	return srv, &cookie
}

func TestDeezerStatuses(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
		want       string
		max        int
	}{
		{"lossless", `{"results":{"USER":{"USER_ID":42,"OPTIONS":{"web_lossless":true,"web_hq":true}}}}`, 200, "ok", 2},
		{"hq", `{"results":{"USER":{"USER_ID":"42","OPTIONS":{"mobile_hq":true,"web_lossless":false}}}}`, 200, "ok", 1},
		{"free", `{"results":{"USER":{"USER_ID":42,"OPTIONS":{"web_hq":false}}}}`, 200, "no_subscription", 0},
		{"anonymous", `{"results":{"USER":{"USER_ID":0,"OPTIONS":{}}}}`, 200, "login_failed", 0},
		{"5xx", ``, 503, "unavailable", 0},
		{"array results", `{"results":[]}`, 200, "unavailable", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, cookie := deezerServer(t, c.body, c.status)
			defer srv.Close()
			cfg := config.Config{Source: "deezer", DeezerARL: tARL}
			e := newEnv(t, cfg)
			e.acc.DeezerURL = srv.URL
			acc := e.acc.Get(context.Background(), "deezer", false)
			if acc.Status != c.want {
				t.Fatalf("status %s want %s", acc.Status, c.want)
			}
			if c.want == "ok" && *acc.MaxQuality != c.max {
				t.Errorf("max %d", *acc.MaxQuality)
			}
			if *cookie != tARL {
				t.Errorf("arl cookie not sent")
			}
		})
	}
}

func TestCacheTTLs(t *testing.T) {
	srv := newQobuzServer(map[string]int{tToken: 200})
	defer srv.Close()
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = srv.URL
	now := time.Now()
	e.acc.Now = func() time.Time { return now }
	ctx := context.Background()

	e.acc.Get(ctx, "qobuz", false)
	now = now.Add(9 * time.Minute)
	e.acc.Get(ctx, "qobuz", false)
	if srv.calls != 1 {
		t.Fatalf("ok state must be cached 10 min, calls=%d", srv.calls)
	}
	e.acc.Get(ctx, "qobuz", true) // refresh
	if srv.calls != 2 {
		t.Fatalf("refresh must check again, calls=%d", srv.calls)
	}
	now = now.Add(11 * time.Minute)
	e.acc.Get(ctx, "qobuz", false)
	if srv.calls != 3 {
		t.Fatalf("expired ok state must be checked again, calls=%d", srv.calls)
	}

	srv.set(tToken, 500)
	e.acc.Get(ctx, "qobuz", true)
	base := srv.calls
	now = now.Add(20 * time.Second)
	e.acc.Get(ctx, "qobuz", false)
	if srv.calls != base {
		t.Fatalf("unavailable must be cached 30 s")
	}
	now = now.Add(11 * time.Second)
	e.acc.Get(ctx, "qobuz", false)
	if srv.calls != base+1 {
		t.Fatalf("unavailable must expire after 30 s")
	}
}

const newToken = "TESTNEWTOKEN-zzz"

func put(e *env, token string) (model.Account, error) {
	return e.acc.SetCredentials(context.Background(), "qobuz", CredentialsInput{UserID: "TESTNEWUSER", Token: token})
}

func TestPutGoodCredentialsReplaceAndSurviveRestart(t *testing.T) {
	buf := captureLog(t)
	srv := newQobuzServer(map[string]int{tToken: 200, newToken: 200})
	defer srv.Close()
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = srv.URL
	var changed []string
	e.store.OnChange(func(s string) { changed = append(changed, s) })

	acc, err := put(e, newToken)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Status != "ok" || acc.CredentialsSource != model.CredsSaved {
		t.Fatalf("%+v", acc)
	}
	if len(changed) != 1 || changed[0] != "qobuz" {
		t.Errorf("hook calls: %v", changed)
	}
	q, origin := e.store.Qobuz()
	if q.Token != newToken || origin != model.CredsSaved {
		t.Errorf("not replaced: %+v %s", q, origin)
	}
	// app_id and secrets were not sent: the ones already in use are kept.
	if q.AppID != tApp || len(q.Secrets) != 2 {
		t.Errorf("app_id/secrets not kept: %+v", q)
	}
	// Cache holds the new state.
	if got := e.acc.Get(context.Background(), "qobuz", false); got.CredentialsSource != model.CredsSaved {
		t.Errorf("cache not updated")
	}

	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(e.dir, "credentials.json"))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("credentials.json mode: %v %v", st, err)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(e.dir, ".credentials-*")); len(m) != 0 {
		t.Errorf("temp files left: %v", m)
	}

	// Restart: a new store over the same file.
	e2 := newEnv2(t, e)
	q2, origin2 := e2.store.Qobuz()
	if q2.Token != newToken || origin2 != model.CredsSaved {
		t.Errorf("did not survive restart: %+v %s", q2, origin2)
	}
	if l := contains(buf.String(), newToken, "TESTNEWUSER", tToken); l != "" {
		t.Errorf("log leaks %q: %s", l, buf.String())
	}
}

// newEnv2 simulates a restart: same dir and env, fresh objects.
func newEnv2(t *testing.T, old *env) *env {
	e := &env{dir: old.dir, cfg: old.cfg, red: old.red, rip: old.rip}
	e.store = NewCredentialStore(filepath.Join(old.dir, "credentials.json"), old.cfg, old.rip, old.red)
	e.acc = NewAccountService(e.store, e.red)
	return e
}

func TestPutBadCredentialsKeepThePrevious(t *testing.T) {
	buf := captureLog(t)
	cases := []struct {
		name   string
		status int
		code   apierr.Code
		http   int
	}{
		{"login", 401, apierr.LoginFailed, 422},
		{"app id", 400, apierr.BadAppCredentials, 422},
		{"no subscription", 200, apierr.NoSubscription, 422},
		{"unavailable", 500, apierr.Unavailable, 503},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := newQobuzServer(map[string]int{tToken: 200, newToken: c.status})
			defer srv.Close()
			if c.code == apierr.NoSubscription {
				srv.body = `{"user":{"credential":{"parameters":{}}}}`
			}
			e := newEnv(t, envCfg())
			e.acc.QobuzBase = srv.URL
			fired := false
			e.store.OnChange(func(string) { fired = true })
			_, err := put(e, newToken)
			got := apierr.As(err)
			if got.Code != c.code || got.Status != c.http {
				t.Fatalf("got %s/%d, want %s/%d", got.Code, got.Status, c.code, c.http)
			}
			q, origin := e.store.Qobuz()
			if q.Token != tToken || origin != model.CredsEnv {
				t.Errorf("previous credentials were replaced")
			}
			if fired {
				t.Errorf("hook must not fire")
			}
			if _, err := os.Stat(filepath.Join(e.dir, "credentials.json")); err == nil {
				t.Errorf("credentials.json must not be written")
			}
		})
	}
	if l := contains(buf.String(), newToken, "TESTNEWUSER"); l != "" {
		t.Errorf("log leaks %q", l)
	}
}

func TestDeleteGoesBackToEnvironment(t *testing.T) {
	srv := newQobuzServer(map[string]int{tToken: 200, newToken: 200})
	defer srv.Close()
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = srv.URL
	var changed int
	e.store.OnChange(func(string) { changed++ })
	if _, err := put(e, newToken); err != nil {
		t.Fatal(err)
	}
	acc, err := e.acc.ClearCredentials(context.Background(), "qobuz")
	if err != nil {
		t.Fatal(err)
	}
	if acc.CredentialsSource != model.CredsEnv || acc.Status != "ok" {
		t.Errorf("%+v", acc)
	}
	if q, _ := e.store.Qobuz(); q.Token != tToken {
		t.Errorf("environment credentials not restored")
	}
	if changed != 2 {
		t.Errorf("hook calls = %d", changed)
	}
	e2 := newEnv2(t, e)
	if _, origin := e2.store.Qobuz(); origin != model.CredsEnv {
		t.Errorf("delete did not survive restart")
	}
}

func TestPutDeezer(t *testing.T) {
	srv, cookie := deezerServer(t, `{"results":{"USER":{"USER_ID":42,"OPTIONS":{"web_lossless":true}}}}`, 200)
	defer srv.Close()
	e := newEnv(t, config.Config{Source: "deezer"})
	e.acc.DeezerURL = srv.URL
	acc, err := e.acc.SetCredentials(context.Background(), "deezer", CredentialsInput{ARL: "TESTNEWARL"})
	if err != nil || acc.CredentialsSource != model.CredsSaved || *cookie != "TESTNEWARL" {
		t.Fatalf("%+v %v %s", acc, err, *cookie)
	}
}

func TestPutValidation(t *testing.T) {
	e := newEnv(t, envCfg())
	bad := []CredentialsInput{
		{UserID: "u"},
		{Token: "t"},
		{UserID: "u", Token: "t\nx"},
		{UserID: "u\r", Token: "t"},
		{UserID: "u", Token: "t", AppID: "a\x00"},
		{UserID: "u", Token: "t", Secrets: []string{"ok", "bad\tone"}},
		{UserID: "u", Token: strings.Repeat("x", maxFieldLen+1)},
	}
	for i, in := range bad {
		if _, err := e.acc.SetCredentials(context.Background(), "qobuz", in); apierr.As(err).Code != apierr.InvalidRequest {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if _, err := e.acc.SetCredentials(context.Background(), "deezer", CredentialsInput{ARL: "a\nb"}); apierr.As(err).Code != apierr.InvalidRequest {
		t.Errorf("deezer newline accepted")
	}
}

func TestCorruptFileFallsBackToEnvironment(t *testing.T) {
	buf := captureLog(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "credentials.json")
	os.WriteFile(path, []byte(`{"qobuz": {"token": "TESTCORRUPTVALUE" `), 0o600)
	e := newEnv(t, envCfg())
	e.store = NewCredentialStore(path, e.cfg, e.rip, e.red)
	q, origin := e.store.Qobuz()
	if q.Token != tToken || origin != model.CredsEnv {
		t.Errorf("did not fall back: %s", origin)
	}
	if !strings.Contains(buf.String(), "corrupt") || strings.Contains(buf.String(), "TESTCORRUPTVALUE") {
		t.Errorf("log: %q", buf.String())
	}
}

func TestRipGetsTheNewKeyAndTempConfigIsRemoved(t *testing.T) {
	srv := newQobuzServer(map[string]int{tToken: 200, newToken: 200})
	defer srv.Close()
	e := newEnv(t, envCfg())
	e.acc.QobuzBase = srv.URL

	var seen []string
	var paths []string
	var cmdlines []string
	e.s.runner = fakeRunner(func(ctx context.Context, args ...string) (RipResult, error) {
		cmdlines = append(cmdlines, strings.Join(args, " "))
		for i, a := range args {
			if a == "--config-path" {
				data, err := os.ReadFile(args[i+1])
				if err != nil {
					t.Errorf("config not readable: %v", err)
				}
				seen = append(seen, string(data))
				paths = append(paths, args[i+1])
			}
		}
		return RipResult{Stdout: "[]"}, nil
	})
	ctx := context.Background()
	if _, err := e.s.Search(ctx, "", "q", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := put(e, newToken); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Search(ctx, "", "q", 1); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("runs: %d", len(seen))
	}
	if !strings.Contains(seen[0], tToken) || strings.Contains(seen[0], newToken) {
		t.Errorf("first run must use the environment token")
	}
	if !strings.Contains(seen[1], newToken) || strings.Contains(seen[1], tToken) {
		t.Errorf("second run must use the new token")
	}
	// The rest of the base config is kept and values are valid TOML strings.
	if !strings.Contains(seen[1], `folder = '/tmp/x'`) && !strings.Contains(seen[1], `folder = "/tmp/x"`) {
		t.Errorf("base config lost:\n%s", seen[1])
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("temp config %s not removed", p)
		}
	}
	if l := contains(strings.Join(cmdlines, "\n"), newToken, tToken, tUser); l != "" {
		t.Errorf("credential on the command line: %s", l)
	}
	if l := leftoverConfigs(t, e.dir); len(l) != 0 {
		t.Errorf("leftovers: %v", l)
	}
}

func TestRipConfigEscapesTOML(t *testing.T) {
	e := newEnv(t, config.Config{Source: "qobuz"})
	weird := `a"b\c'd` + "\u00e9"
	path, cleanup, err := e.rip.Build(QobuzCreds{UserID: "1", Token: weird, Secrets: []string{`s"1`}}, DeezerCreds{ARL: `x"y`})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	data, _ := os.ReadFile(path)
	m := map[string]any{}
	if err := toml.Unmarshal(data, &m); err != nil {
		t.Fatalf("invalid TOML: %v\n%s", err, data)
	}
	if str(m, "qobuz", "password_or_token") != weird || strs(m, "qobuz", "secrets")[0] != `s"1` || str(m, "deezer", "arl") != `x"y` {
		t.Errorf("values changed on the way:\n%s", data)
	}
}
