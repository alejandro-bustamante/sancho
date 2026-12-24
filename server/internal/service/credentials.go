package service

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
)

// QobuzCreds are the Qobuz credentials. AppID and Secrets are optional.
type QobuzCreds struct {
	UserID  string   `json:"user_id"`
	Token   string   `json:"token"`
	AppID   string   `json:"app_id,omitempty"`
	Secrets []string `json:"secrets,omitempty"`
}

// DeezerCreds holds the Deezer arl cookie.
type DeezerCreds struct {
	ARL string `json:"arl"`
}

type savedCreds struct {
	Qobuz  *QobuzCreds  `json:"qobuz,omitempty"`
	Deezer *DeezerCreds `json:"deezer,omitempty"`
}

// CredentialStore keeps credentials saved through the API. They live in
// plain text in a 0600 file because rip needs to read them. A saved set
// takes priority over the environment, per source.
type CredentialStore struct {
	mu    sync.RWMutex
	path  string
	saved savedCreds
	env   config.Config
	base  *RipConfig
	red   *redact.Redactor
	hooks []func(source string)
}

// NewCredentialStore loads path. A missing file is fine; an unreadable one
// is reported (without its content) and the environment is used instead.
func NewCredentialStore(path string, env config.Config, base *RipConfig, red *redact.Redactor) *CredentialStore {
	s := &CredentialStore{path: path, env: env, base: base, red: red}
	s.red.Add(env.Secrets()...)
	s.Reload()
	return s
}

// Reload reads the file again.
func (s *CredentialStore) Reload() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = savedCreds{}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		log.Printf("credentials: the saved credentials file is unreadable; using environment settings")
		return
	}
	var c savedCreds
	if err := json.Unmarshal(data, &c); err != nil {
		log.Printf("credentials: the saved credentials file is corrupt; using environment settings")
		return
	}
	s.saved = c
	s.registerLocked()
}

// OnChange registers a hook called after credentials of a source are saved
// or deleted. The download queue uses it to resume. Hooks run synchronously
// with no lock held and must not block.
func (s *CredentialStore) OnChange(fn func(source string)) {
	s.mu.Lock()
	s.hooks = append(s.hooks, fn)
	s.mu.Unlock()
}

func (s *CredentialStore) registerLocked() {
	if q := s.saved.Qobuz; q != nil {
		s.red.Add(q.UserID, q.Token, q.AppID)
		s.red.Add(q.Secrets...)
	}
	if d := s.saved.Deezer; d != nil {
		s.red.Add(d.ARL)
	}
}

// Qobuz returns the credentials in use and where they come from. A missing
// app_id or secrets falls back to the rip base config.
func (s *CredentialStore) Qobuz() (QobuzCreds, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var q QobuzCreds
	origin := model.CredsNone
	if s.saved.Qobuz != nil {
		q, origin = *s.saved.Qobuz, model.CredsSaved
	} else if s.env.QobuzUserID != "" && s.env.QobuzToken != "" {
		q = QobuzCreds{UserID: s.env.QobuzUserID, Token: s.env.QobuzToken, AppID: s.env.QobuzAppID, Secrets: s.env.QobuzSecrets}
		origin = model.CredsEnv
	}
	if origin != model.CredsNone && (q.AppID == "" || len(q.Secrets) == 0) && s.base != nil {
		if m, err := s.base.Base(); err == nil {
			if q.AppID == "" {
				q.AppID = str(m, "qobuz", "app_id")
			}
			if len(q.Secrets) == 0 {
				q.Secrets = strs(m, "qobuz", "secrets")
			}
		}
	}
	return q, origin
}

// Deezer returns the credentials in use and where they come from.
func (s *CredentialStore) Deezer() (DeezerCreds, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.saved.Deezer != nil {
		return *s.saved.Deezer, model.CredsSaved
	}
	if s.env.DeezerARL != "" {
		return DeezerCreds{ARL: s.env.DeezerARL}, model.CredsEnv
	}
	return DeezerCreds{}, model.CredsNone
}

// Origin tells where the credentials of source come from.
func (s *CredentialStore) Origin(source string) string {
	if source == config.SourceDeezer {
		_, o := s.Deezer()
		return o
	}
	_, o := s.Qobuz()
	return o
}

// Save stores creds (*QobuzCreds or *DeezerCreds) for source.
func (s *CredentialStore) Save(source string, creds any) error {
	return s.update(source, func(c *savedCreds) {
		switch v := creds.(type) {
		case *QobuzCreds:
			c.Qobuz = v
		case *DeezerCreds:
			c.Deezer = v
		}
	})
}

// Delete removes the saved credentials of source, falling back to the environment.
func (s *CredentialStore) Delete(source string) error {
	return s.update(source, func(c *savedCreds) {
		if source == config.SourceDeezer {
			c.Deezer = nil
		} else {
			c.Qobuz = nil
		}
	})
}

func (s *CredentialStore) update(source string, apply func(*savedCreds)) error {
	s.mu.Lock()
	next := s.saved
	apply(&next)
	if err := writeFileAtomic(s.path, next); err != nil {
		s.mu.Unlock()
		log.Printf("credentials: could not write the credentials file")
		return fmt.Errorf("could not save the credentials")
	}
	s.saved = next
	s.registerLocked()
	hooks := append([]func(string){}, s.hooks...)
	s.mu.Unlock()
	for _, fn := range hooks {
		fn(source)
	}
	return nil
}

// writeFileAtomic writes v as JSON to a temp file in the same folder, syncs
// it and renames it over path. CreateTemp makes the file with mode 0600.
func writeFileAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".credentials-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil { // best effort: persist the rename
		_ = d.Sync()
		d.Close()
	}
	return nil
}
