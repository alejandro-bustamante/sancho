package config

import (
	"log"
	"os"
	"path/filepath"
	"sync"
)

func isDev() bool {
	return os.Getenv("SANCHO_ENV") == "dev"
}

var (
	DBPath       string
	SanchoPath   string
	HttpPort     string
	FrontendPath string
	LibraryPath  string
	APIKey       string // empty: no authentication
	// streamrip config file, written by entrypoint.sh
	RipConfigPath string
)

// Default download source, from SANCHO_SOURCE. It can be changed at runtime
var (
	sourceMu sync.RWMutex
	source   = "qobuz"
)

func ValidSource(s string) bool {
	return s == "qobuz" || s == "deezer"
}

func DefaultSource() string {
	sourceMu.RLock()
	defer sourceMu.RUnlock()
	return source
}

func SetDefaultSource(s string) {
	sourceMu.Lock()
	defer sourceMu.Unlock()
	source = s
}

func init() {
	if s := os.Getenv("SANCHO_SOURCE"); ValidSource(s) {
		source = s
	} else if s != "" {
		log.Printf("Invalid SANCHO_SOURCE %q, using qobuz", s)
	}

	APIKey = os.Getenv("SANCHO_API_KEY")

	if isDev() {
		DBPath = os.Getenv("DB_PATH")
		SanchoPath = os.Getenv("SANCHO_PATH")
		HttpPort = os.Getenv("HTTP_PORT")
		FrontendPath = os.Getenv("FRONTEND_PATH")
		LibraryPath = filepath.Join(SanchoPath, "library")
		home, _ := os.UserHomeDir()
		RipConfigPath = filepath.Join(home, ".config", "streamrip", "config.toml")
	} else {
		DBPath = "/data/database.sancho"
		SanchoPath = "/sancho"
		HttpPort = "5400"
		FrontendPath = "/app/build"
		LibraryPath = "/sancho/library"
		RipConfigPath = "/root/.config/streamrip/config.toml"
	}
}
