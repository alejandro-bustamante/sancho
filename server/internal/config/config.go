package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Version is reported by /api/v1/health. Set it with -ldflags "-X".
var Version = "dev"

const (
	SourceQobuz  = "qobuz"
	SourceDeezer = "deezer"
)

// Config holds every setting read from the environment.
type Config struct {
	DBPath       string
	SanchoPath   string
	HttpPort     string
	FrontendPath string
	LibraryPath  string

	// Source is the default music source (SANCHO_SOURCE).
	Source string
	// APIKey protects /api and /library when not empty (SANCHO_API_KEY).
	APIKey string
	// WebEnabled serves the legacy web UI, /api/proxy and /api/index.
	WebEnabled bool

	QobuzToken   string
	QobuzUserID  string
	QobuzAppID   string
	QobuzSecrets []string
	DeezerARL    string
}

// ValidSource reports whether s is a supported source.
func ValidSource(s string) bool {
	return s == SourceQobuz || s == SourceDeezer
}

// Secrets lists every credential value that must never be shown or logged.
func (c Config) Secrets() []string {
	list := []string{c.QobuzToken, c.QobuzUserID, c.QobuzAppID, c.DeezerARL, c.APIKey}
	return append(list, c.QobuzSecrets...)
}

// Load reads the configuration through getenv.
func Load(getenv func(string) string) (Config, error) {
	var c Config
	if getenv("SANCHO_ENV") == "dev" {
		c.DBPath = getenv("DB_PATH")
		c.SanchoPath = getenv("SANCHO_PATH")
		c.HttpPort = getenv("HTTP_PORT")
		c.FrontendPath = getenv("FRONTEND_PATH")
		c.LibraryPath = filepath.Join(c.SanchoPath, "library")
	} else {
		c.DBPath = "/data/database.sancho"
		c.SanchoPath = "/sancho"
		c.HttpPort = "5400"
		c.FrontendPath = "/app/build"
		c.LibraryPath = "/sancho/library"
	}

	c.QobuzToken = getenv("QOBUZ_PASSWORD_OR_TOKEN")
	c.QobuzUserID = getenv("QOBUZ_USER_ID")
	c.QobuzAppID = getenv("QOBUZ_APP_ID")
	for _, s := range strings.Split(getenv("QOBUZ_SECRETS"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.QobuzSecrets = append(c.QobuzSecrets, s)
		}
	}
	c.DeezerARL = getenv("DEEZER_ARL")
	c.APIKey = getenv("SANCHO_API_KEY")

	c.Source = strings.ToLower(strings.TrimSpace(getenv("SANCHO_SOURCE")))
	if c.Source == "" {
		c.Source = SourceQobuz
	}
	if !ValidSource(c.Source) {
		return c, fmt.Errorf("invalid SANCHO_SOURCE %q: use %q or %q", c.Source, SourceQobuz, SourceDeezer)
	}

	switch strings.ToLower(strings.TrimSpace(getenv("SANCHO_WEB"))) {
	case "", "on":
		c.WebEnabled = true
	case "off":
		c.WebEnabled = false
	default:
		return c, fmt.Errorf("invalid SANCHO_WEB %q: use \"on\" or \"off\"", getenv("SANCHO_WEB"))
	}
	return c, nil
}

// Package-level copies kept for existing code. LoadErr must be checked at
// startup.
var (
	Current      Config
	LoadErr      error
	DBPath       string
	SanchoPath   string
	HttpPort     string
	FrontendPath string
	LibraryPath  string
)

func init() {
	Current, LoadErr = Load(os.Getenv)
	DBPath = Current.DBPath
	SanchoPath = Current.SanchoPath
	HttpPort = Current.HttpPort
	FrontendPath = Current.FrontendPath
	LibraryPath = Current.LibraryPath
}
