package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
)

// Fake values, only used by tests.
const (
	tUser   = "TESTUSER12345"
	tToken  = "TESTTOKENabcdef"
	tApp    = "TESTAPP999"
	tSecA   = "TESTSECRETAAA"
	tSecB   = "TESTSECRETBBB"
	tARL    = "TESTARLvalue"
	tAPIKey = "TESTAPIKEY-01"
)

const baseToml = `[downloads]
folder = "/tmp/x"

[qobuz]
quality = 2
use_auth_token = true
email_or_userid = ""
password_or_token = ""
app_id = "BASEAPPID1"
secrets = ["BASESECRET1"]

[deezer]
quality = 0
arl = ""
use_deezloader = false

[misc]
version = "2.0.6"
`

// TestMain lets the test binary act as a fake rip (see TestExecRunner).
func TestMain(m *testing.M) {
	switch os.Getenv("SANCHO_FAKE_RIP") {
	case "":
		os.Exit(m.Run())
	case "fail":
		fmt.Println("IneligibleError: Free accounts are not eligible to download tracks.")
		os.Exit(1)
	case "sleep":
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

type fakeRunner func(ctx context.Context, args ...string) (RipResult, error)

func (f fakeRunner) Run(ctx context.Context, args ...string) (RipResult, error) {
	return f(ctx, args...)
}

type env struct {
	dir   string
	cfg   config.Config
	red   *redact.Redactor
	rip   *RipConfig
	store *CredentialStore
	acc   *AccountService
	s     *Streamrip
}

// newEnv builds the services over a temp dir with a base rip config.
func newEnv(t *testing.T, cfg config.Config) *env {
	t.Helper()
	dir := t.TempDir()
	if cfg.Source == "" {
		cfg.Source = config.SourceQobuz
	}
	e := &env{dir: dir, cfg: cfg, red: redact.New()}
	basePath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(basePath, []byte(baseToml), 0o600); err != nil {
		t.Fatal(err)
	}
	e.rip = &RipConfig{Path: basePath, TempDir: dir, Redactor: e.red}
	e.store = NewCredentialStore(filepath.Join(dir, "credentials.json"), cfg, e.rip, e.red)
	e.acc = NewAccountService(e.store, e.red)
	e.s = NewStreamrip(nil, nil, nil, cfg, e.rip, e.store, e.acc, e.red)
	return e
}

func envCfg() config.Config {
	return config.Config{
		Source: config.SourceQobuz, APIKey: tAPIKey, WebEnabled: true,
		QobuzUserID: tUser, QobuzToken: tToken, QobuzAppID: tApp, QobuzSecrets: []string{tSecA, tSecB},
	}
}

func leftoverConfigs(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "rip-config-*"))
	return m
}

func contains(s string, subs ...string) string {
	for _, v := range subs {
		if v != "" && strings.Contains(s, v) {
			return v
		}
	}
	return ""
}
