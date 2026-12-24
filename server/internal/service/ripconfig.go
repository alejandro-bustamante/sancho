package service

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/alejandro-bustamante/sancho/server/internal/redact"
	"github.com/pelletier/go-toml/v2"
)

// RipConfig builds the per-run config file handed to rip.
type RipConfig struct {
	// Path is the config rip would use by default (written by entrypoint.sh).
	Path string
	// TemplatePath is used when Path does not exist.
	TemplatePath string
	// TempDir is where per-run files are created ("" = system temp dir).
	TempDir  string
	Redactor *redact.Redactor
}

// DefaultRipConfig points at the same place entrypoint.sh writes to.
func DefaultRipConfig(r *redact.Redactor) *RipConfig {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".config", "streamrip")
	return &RipConfig{
		Path:         filepath.Join(dir, "config.toml"),
		TemplatePath: filepath.Join(dir, "config.template.toml"),
		Redactor:     r,
	}
}

// Base reads the existing rip config and registers its credentials for
// redaction. It returns an empty map when no file exists.
func (rc *RipConfig) Base() (map[string]any, error) {
	data, err := os.ReadFile(rc.Path)
	if os.IsNotExist(err) && rc.TemplatePath != "" {
		data, err = os.ReadFile(rc.TemplatePath)
	}
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the rip base config")
	}
	m := map[string]any{}
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("cannot parse the rip base config")
	}
	if rc.Redactor != nil {
		rc.Redactor.Add(str(m, "qobuz", "email_or_userid"), str(m, "qobuz", "password_or_token"),
			str(m, "qobuz", "app_id"), str(m, "deezer", "arl"))
		rc.Redactor.Add(strs(m, "qobuz", "secrets")...)
	}
	return m, nil
}

// Build writes a temporary 0600 config with the given credentials applied
// over the base one. The caller must run cleanup when rip has finished.
func (rc *RipConfig) Build(q QobuzCreds, d DeezerCreds) (path string, cleanup func(), err error) {
	m, err := rc.Base()
	if err != nil {
		return "", nil, err
	}
	if len(m) == 0 { // no base config: let rip use its own default
		return "", func() {}, nil
	}
	if q.UserID != "" && q.Token != "" {
		sec := section(m, "qobuz")
		sec["use_auth_token"] = true
		sec["email_or_userid"] = q.UserID
		sec["password_or_token"] = q.Token
		if q.AppID != "" {
			sec["app_id"] = q.AppID
		}
		if len(q.Secrets) > 0 {
			list := make([]any, len(q.Secrets))
			for i, s := range q.Secrets {
				list[i] = s
			}
			sec["secrets"] = list
		}
	}
	if d.ARL != "" {
		sec := section(m, "deezer")
		sec["arl"] = d.ARL
		sec["use_deezloader"] = false
	}
	data, err := toml.Marshal(m)
	if err != nil {
		return "", nil, fmt.Errorf("cannot build the rip config")
	}
	f, err := os.CreateTemp(rc.TempDir, "rip-config-*.toml") // created with mode 0600
	if err != nil {
		return "", nil, fmt.Errorf("cannot create the rip config")
	}
	name := f.Name()
	cleanup = func() { os.Remove(name) }
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		cleanup()
		return "", nil, fmt.Errorf("cannot write the rip config")
	}
	return name, cleanup, nil
}

func section(m map[string]any, name string) map[string]any {
	if s, ok := m[name].(map[string]any); ok {
		return s
	}
	s := map[string]any{}
	m[name] = s
	return s
}

func str(m map[string]any, sec, key string) string {
	if s, ok := m[sec].(map[string]any); ok {
		if v, ok := s[key].(string); ok {
			return v
		}
	}
	return ""
}

func strs(m map[string]any, sec, key string) []string {
	var out []string
	if s, ok := m[sec].(map[string]any); ok {
		if list, ok := s[key].([]any); ok {
			for _, v := range list {
				if t, ok := v.(string); ok && t != "" {
					out = append(out, t)
				}
			}
		}
	}
	return out
}
