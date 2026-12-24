package service

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
)

// RipResult is the raw outcome of one rip run. rip writes its errors to
// stdout (rich tracebacks), so both streams must be inspected.
type RipResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// RipRunner runs rip. Tests replace it.
type RipRunner interface {
	Run(ctx context.Context, args ...string) (RipResult, error)
}

// ExecRunner runs the rip executable. Bin defaults to "rip".
type ExecRunner struct {
	Bin string
}

func (r ExecRunner) bin() string {
	if r.Bin == "" {
		return "rip"
	}
	return r.Bin
}

// Check reports whether the executable can be found.
func (r ExecRunner) Check() error {
	if _, err := exec.LookPath(r.bin()); err != nil {
		return apierr.New(apierr.Unavailable, "rip no está instalado en el servidor.")
	}
	return nil
}

// Run returns an *apierr.Error when rip cannot start or the context ends.
// A non-zero exit code is not an error here: the caller classifies the output.
func (r ExecRunner) Run(ctx context.Context, args ...string) (RipResult, error) {
	if err := r.Check(); err != nil {
		return RipResult{}, err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, r.bin(), args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := RipResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return res, apierr.New(apierr.Timeout, "La operación tardó demasiado y se canceló.")
		}
		return res, ctx.Err()
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	default:
		return res, apierr.New(apierr.Unavailable, "No se pudo ejecutar rip.")
	}
	return res, nil
}

// Quality limits of each source.
func qualityRange(source string) (min, max int) {
	if source == config.SourceDeezer {
		return 0, 2
	}
	return 1, 4
}

// classifyRip maps the (already redacted) output of a failed rip run to an
// API error. It returns nil when nothing known is found.
func classifyRip(source, output string) *apierr.Error {
	name := strings.ToUpper(source[:1]) + source[1:]
	has := func(s string) bool { return strings.Contains(output, s) }
	low := strings.ToLower(output)
	switch {
	case has("InvalidAppIdError") || has("InvalidAppSecretError"):
		return apierr.New(apierr.BadAppCredentials, "El app_id o los secrets de "+name+" no son válidos.")
	case has("IneligibleError"):
		return apierr.New(apierr.NoSubscription, "La cuenta de "+name+" no tiene una suscripción activa.")
	case has("AuthenticationError") || has("MissingCredentialsError"):
		return apierr.New(apierr.LoginFailed, "No se pudo iniciar sesión en "+name+". Revisa las credenciales.")
	case strings.Contains(low, "requested quality is not available"):
		return apierr.New(apierr.QualityNotAllowed, "La calidad pedida no está incluida en el plan de "+name+".")
	case has("NonStreamableError") || strings.Contains(low, "not available"):
		return apierr.New(apierr.NotAvailable, "La canción no está disponible en "+name+" (o en tu región).")
	}
	return nil
}

var blankLines = regexp.MustCompile(`\n\s*\n+`)

// tail returns the last chars of an already redacted text, for messages.
func tail(text string, n int) string {
	text = strings.TrimSpace(blankLines.ReplaceAllString(text, "\n"))
	if len(text) > n {
		text = "..." + text[len(text)-n:]
	}
	return text
}
