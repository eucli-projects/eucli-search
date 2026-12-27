package redact

import (
	"strings"
	"testing"
)

func TestRedactorMasksAllSiblingSecretsLongestFirst(t *testing.T) {
	shortTok := "demo-" + "tok-aaaa"
	longTok := shortTok + "-extended"
	siblingTok := "demo-" + "other-bbbb"
	r := New(shortTok, longTok, siblingTok, "  ", "ab")
	raw := "upstream failed with " + longTok + " and sibling " + siblingTok + " and " + shortTok
	got := r.Text(raw)
	for _, secret := range []string{longTok, shortTok, siblingTok} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted output leaked secret %q: %s", secret, got)
		}
	}
	if strings.Contains(got, "-extended") {
		t.Fatalf("shorter secret replaced prefix before longer secret: %s", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in %s", got)
	}
}

func TestMaskKeyHidesMiddleWithoutLeakingShortKeys(t *testing.T) {
	if got := MaskKey(""); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	if got := MaskKey("12345678"); got != "[REDACTED]" {
		t.Fatalf("short key must be fully masked, got %q", got)
	}
	got := MaskKey("demo-" + "aaaa1111bbbb")
	if got != "demo...bbbb" {
		t.Fatalf("unexpected masked preview: %q", got)
	}
}
