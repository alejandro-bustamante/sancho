package redact

import (
	"strings"
	"testing"
)

func TestTextHidesSecretsAnsiAndTokens(t *testing.T) {
	r := New("TESTTOKEN", "12345678", "app-77", "SECRETA", "SECRETB", "arl value", "KEY-XYZ", "")
	in := "\x1b[31mparams: token=TESTTOKEN user=12345678 app=app-77 s=SECRETA,SECRETB arl=arl value key=KEY-XYZ\x1b[0m " +
		"enc=a%20b long=" + strings.Repeat("Ab1_-", 6) + " short=abc"
	out := r.Text(in)
	for _, leak := range []string{"TESTTOKEN", "12345678", "app-77", "SECRETA", "SECRETB", "arl value", "KEY-XYZ", "\x1b", strings.Repeat("Ab1_-", 6)} {
		if strings.Contains(out, leak) {
			t.Errorf("output still contains %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "short=abc") {
		t.Errorf("short words must stay: %s", out)
	}
}

func TestUrlEncodedValueIsHidden(t *testing.T) {
	r := New("a b&c")
	if out := r.Text("x=a+b%26c"); strings.Contains(out, "a+b%26c") {
		t.Errorf("encoded secret leaked: %s", out)
	}
}

func TestAddedValuesAreRemembered(t *testing.T) {
	r := New()
	r.Add("OLDVALUE")
	r.Add("NEWVALUE")
	if out := r.Text("OLDVALUE NEWVALUE"); strings.Contains(out, "VALUE") {
		t.Errorf("leak: %s", out)
	}
}

func TestLongestValueFirst(t *testing.T) {
	r := New("abcd", "abcdefgh")
	if out := r.Text("abcdefgh"); strings.Contains(out, "efgh") {
		t.Errorf("partial redaction: %s", out)
	}
}
