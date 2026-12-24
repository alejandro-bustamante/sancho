// Package redact hides credentials in text coming from external tools.
package redact

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const mask = "***"

var (
	ansiRe  = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	tokenRe = regexp.MustCompile(`[A-Za-z0-9_-]{28,}`)
)

// Redactor masks known secret values, ANSI codes and token-like strings.
// Values are only ever added, never forgotten: a secret that was replaced
// may still be used by a running process.
type Redactor struct {
	mu     sync.RWMutex
	seen   map[string]bool
	values []string
}

// New builds a Redactor with initial values.
func New(values ...string) *Redactor {
	r := &Redactor{seen: map[string]bool{}}
	r.Add(values...)
	return r
}

// Add registers more secret values. Empty values are ignored; longer values
// are replaced first so overlapping secrets are fully hidden.
func (r *Redactor) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		for _, c := range []string{v, url.QueryEscape(v)} {
			if c != "" && !r.seen[c] {
				r.seen[c] = true
				r.values = append(r.values, c)
			}
		}
	}
	sort.Slice(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

// Text returns text without ANSI codes and without any secret value.
func (r *Redactor) Text(text string) string {
	text = ansiRe.ReplaceAllString(text, "")
	r.mu.RLock()
	for _, v := range r.values {
		text = strings.ReplaceAll(text, v, mask)
	}
	r.mu.RUnlock()
	return tokenRe.ReplaceAllString(text, mask)
}
