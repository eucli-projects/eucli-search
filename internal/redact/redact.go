package redact

import "strings"

const maskedPlaceholder = "[REDACTED]"

// Redactor scrubs all configured secret tokens from arbitrary text and errors.
type Redactor struct {
	secrets []string
}

// New builds a Redactor that masks every non-empty secret (longest first to avoid partial leaks).
func New(secrets ...string) *Redactor {
	seen := make(map[string]struct{}, len(secrets))
	cleaned := make([]string, 0, len(secrets))
	for _, raw := range secrets {
		s := strings.TrimSpace(raw)
		if len(s) < 4 {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		cleaned = append(cleaned, s)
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
