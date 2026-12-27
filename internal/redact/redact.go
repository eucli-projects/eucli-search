package redact

import (
	"net/url"
	"strings"
)

const maskedPlaceholder = "[REDACTED]"

// Redactor scrubs all configured secret tokens (raw and URL-escaped forms) from arbitrary text and errors.
type Redactor struct {
	secrets []string
}

// New builds a Redactor that masks every non-empty secret and its URL-encoded variants (longest first).
func New(secrets ...string) *Redactor {
	seen := make(map[string]struct{}, len(secrets)*2)
	cleaned := make([]string, 0, len(secrets)*2)
	add := func(candidate string) {
		if len(candidate) < 4 {
			return
		}
		if _, dup := seen[candidate]; dup {
			return
		}
		seen[candidate] = struct{}{}
		cleaned = append(cleaned, candidate)
	}
	for _, raw := range secrets {
		s := strings.TrimSpace(raw)
		if len(s) < 4 {
			continue
		}
		add(s)
		add(url.QueryEscape(s))
		add(url.PathEscape(s))
	}
	sortByLengthDesc(cleaned)
	return &Redactor{secrets: cleaned}
}

// Text replaces every registered secret in input with [REDACTED].
func (r *Redactor) Text(input string) string {
	if r == nil || len(r.secrets) == 0 || input == "" {
		return input
	}
	out := input
	for _, sec := range r.secrets {
		if strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, maskedPlaceholder)
		}
	}
	return out
}

// MaskKey returns a human-readable redacted preview for diagnostics without exposing secrets.
func MaskKey(key string) string {
	s := strings.TrimSpace(key)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return maskedPlaceholder
	}
	return s[:4] + "..." + s[len(s)-4:]
}

func sortByLengthDesc(items []string) {
	for i := 1; i < len(items); i++ {
		cur := items[i]
		j := i - 1
		for j >= 0 && len(items[j]) < len(cur) {
			items[j+1] = items[j]
			j--
		}
		items[j+1] = cur
	}
}
