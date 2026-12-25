// Package redact removes things that look like keys before text is stored or
// sent. It reduces accidents; it is not a security boundary.
package redact

import (
	"encoding/base64"
	"regexp"
	"strings"
)

const mask = "[redacted]"

var patterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`),
}

// Redactor masks known secret values and common key shapes.
type Redactor struct{ exact []string }

// New returns a redactor that also masks the given values and their base64 forms.
func New(secrets ...string) *Redactor {
	r := &Redactor{}
	for _, s := range secrets {
		if len(s) < 8 {
			continue
		}
		r.exact = append(r.exact, s,
			base64.StdEncoding.EncodeToString([]byte(s)),
			base64.RawURLEncoding.EncodeToString([]byte(s)))
	}
	return r
}

// Leaked reports whether text contains one of the known secret values.
func (r *Redactor) Leaked(text string) bool {
	for _, s := range r.exact {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

// String returns text with secrets masked.
func (r *Redactor) String(text string) string {
	for _, s := range r.exact {
		text = strings.ReplaceAll(text, s, mask)
	}
	for _, p := range patterns {
		text = p.ReplaceAllString(text, mask)
	}
	return text
}
