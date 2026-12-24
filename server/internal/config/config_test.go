package config

import "testing"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != SourceQobuz || !c.WebEnabled || c.APIKey != "" || c.DBPath != "/data/database.sancho" || c.HttpPort != "5400" {
		t.Errorf("%+v", c)
	}
}

func TestLoadValues(t *testing.T) {
	c, err := Load(env(map[string]string{
		"SANCHO_SOURCE": " Deezer ", "SANCHO_WEB": "OFF", "SANCHO_API_KEY": "k",
		"QOBUZ_SECRETS": "a, b,,c", "DEEZER_ARL": "arl", "SANCHO_ENV": "dev", "SANCHO_PATH": "/x", "DB_PATH": "/x/db",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != "deezer" || c.WebEnabled || c.APIKey != "k" || len(c.QobuzSecrets) != 3 || c.DBPath != "/x/db" {
		t.Errorf("%+v", c)
	}
	if got := len(c.Secrets()); got != 5+3 {
		t.Errorf("Secrets() = %d values", got)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	if _, err := Load(env(map[string]string{"SANCHO_SOURCE": "tidal"})); err == nil {
		t.Error("invalid SANCHO_SOURCE must fail")
	}
	if _, err := Load(env(map[string]string{"SANCHO_WEB": "of"})); err == nil {
		t.Error("invalid SANCHO_WEB must fail")
	}
}
