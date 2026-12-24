package service

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
)

const ineligibleTraceback = `[10:11:12] INFO     Logging in to qobuz
╭───────────────────── Traceback (most recent call last) ─────────────────────╮
│ /usr/lib/python3.12/site-packages/streamrip/rip/cli.py:411 in search        │
│                                                                             │
│ ❱ 411 │   │   │   │   await main.search_output_stdout(                      │
│                                                                             │
│ /usr/lib/python3.12/site-packages/streamrip/client/qobuz.py:208 in login    │
│                                                                             │
│ ❱ 208 │   │   │   raise IneligibleError("Free accounts are not eligible")   │
╰─────────────────────────────────────────────────────────────────────────────╯
IneligibleError: Free accounts are not eligible to download tracks.
`

func TestClassifyRip(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want apierr.Code
	}{
		{"ineligible traceback", ineligibleTraceback, apierr.NoSubscription},
		{"authentication", "AuthenticationError: Invalid credentials", apierr.LoginFailed},
		{"missing credentials", "MissingCredentialsError", apierr.LoginFailed},
		{"app id", "InvalidAppIdError: bad", apierr.BadAppCredentials},
		{"app secret", "InvalidAppSecretError", apierr.BadAppCredentials},
		{"non streamable", "NonStreamableError: nope", apierr.NotAvailable},
		{"not available log", "ERROR Track 123 not available for stream on qobuz", apierr.NotAvailable},
		{"quality", "NonStreamableError: The requested quality is not available with your subscription.", apierr.QualityNotAllowed},
	}
	for _, c := range cases {
		e := classifyRip("qobuz", c.out)
		if e == nil || e.Code != c.want {
			t.Errorf("%s: got %v, want %s", c.name, e, c.want)
		}
	}
	if e := classifyRip("qobuz", "something else"); e != nil {
		t.Errorf("unknown output must not be classified, got %v", e)
	}
}

func TestSearchClassifiesStdoutFailure(t *testing.T) {
	e := newEnv(t, envCfg())
	e.s.runner = fakeRunner(func(ctx context.Context, args ...string) (RipResult, error) {
		return RipResult{Stdout: ineligibleTraceback, ExitCode: 1}, nil
	})
	_, err := e.s.Search(context.Background(), "", "queen", 5)
	if got := apierr.As(err); got.Code != apierr.NoSubscription {
		t.Fatalf("got %v", err)
	}
}

func TestSearchFailureDoesNotLeakCredentials(t *testing.T) {
	e := newEnv(t, envCfg())
	e.s.runner = fakeRunner(func(ctx context.Context, args ...string) (RipResult, error) {
		out := "params: {'user_id': '" + tUser + "', 'user_auth_token': '" + tToken + "', 'app_id': '" + tApp + "'}\nboom"
		return RipResult{Stdout: out, Stderr: tSecA, ExitCode: 1}, nil
	})
	_, err := e.s.Search(context.Background(), "", "queen", 5)
	e1 := apierr.As(err)
	if e1.Code != apierr.Internal {
		t.Fatalf("got %v", e1)
	}
	if l := contains(e1.Message, tUser, tToken, tApp, tSecA); l != "" {
		t.Errorf("message leaks %q: %s", l, e1.Message)
	}
}

func TestDownloadWithoutJSONIsClassified(t *testing.T) {
	e := newEnv(t, envCfg())
	res := RipResult{Stdout: "ERROR Track 99 not available for stream on qobuz\n"}
	if _, err := extractDownloadPath(res.Stdout); err == nil {
		t.Fatal("expected no JSON block")
	}
	if got := e.s.ripFailure("qobuz", res, "x"); got.Code != apierr.NotAvailable {
		t.Fatalf("got %v", got)
	}
}

func TestExtractDownloadPath(t *testing.T) {
	out := "log\n ---BEGIN JSON---\n{\"downloadPath\": \"/music/Averyveryverylongfilenamewithoutspaces12345/a.flac\"}\n---END JSON---\n"
	p, err := extractDownloadPath(out)
	if err != nil || p != "/music/Averyveryverylongfilenamewithoutspaces12345/a.flac" {
		t.Fatalf("%q %v", p, err)
	}
}

func TestExecRunner(t *testing.T) {
	r := ExecRunner{Bin: os.Args[0]}

	t.Setenv("SANCHO_FAKE_RIP", "fail")
	res, err := r.Run(context.Background())
	if err != nil || res.ExitCode != 1 || !strings.Contains(res.Stdout, "IneligibleError") {
		t.Fatalf("res=%+v err=%v", res, err)
	}

	t.Setenv("SANCHO_FAKE_RIP", "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err = r.Run(ctx)
	if apierr.As(err).Code != apierr.Timeout {
		t.Fatalf("expected timeout, got %v", err)
	}

	if err := (ExecRunner{Bin: "definitely-not-rip-xyz"}).Check(); apierr.As(err).Code != apierr.Unavailable {
		t.Fatalf("expected unavailable, got %v", err)
	}
}
