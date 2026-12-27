package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eucli-search/internal/datadir"
	"eucli-search/internal/localfetch"
	"eucli-search/internal/pluginmgr"
	"eucli-search/internal/redact"
)

func TestSecurityPolicySSRFAdversarialAndNormalMatrix(t *testing.T) {
	// High-risk targets MUST be rejected when AllowPrivateNetwork is false.
	blockedURLs := []string{
		"http://127.0.0.1/",
		"http://10.0.0.1/",
		"http://172.16.0.1/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]/",
		"http://[fc00::1]/",
		"http://[fe80::1]/",
		"http://localhost/",
		"http://sub.localhost/",
		"http://printer.local/",
		"http://meta.internal/",
		"http://router.lan/",
		"http://intranet/",
		"file:///etc/passwd",
		"ftp://example.com/resource",
	}
	for _, rawURL := range blockedURLs {
		if _, err := localfetch.Fetch(context.Background(), localfetch.Request{
			URL:                 rawURL,
			Timeout:             2 * time.Second,
			MaxChars:            1000,
			AllowPrivateNetwork: false,
		}); err == nil {
			t.Fatalf("SSRF guard MUST block %q when AllowPrivateNetwork=false", rawURL)
		}
	}

	// Explicit opt-in on loopback succeeds without false-positive rejection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Safe Local</title></head><body><main><p>Explicit opt-in loopback content.</p></main></body></html>`))
	}))
	defer srv.Close()

	if _, err := localfetch.Fetch(context.Background(), localfetch.Request{
		URL:                 srv.URL,
		Timeout:             3 * time.Second,
		MaxChars:            1000,
		AllowPrivateNetwork: false,
	}); err == nil {
		t.Fatalf("loopback server %s MUST be blocked by default", srv.URL)
	}
	doc, err := localfetch.Fetch(context.Background(), localfetch.Request{
		URL:                 srv.URL,
		Timeout:             3 * time.Second,
		MaxChars:            1000,
		AllowPrivateNetwork: true,
	})
	if err != nil || doc.Title != "Safe Local" || !strings.Contains(doc.Content, "Explicit opt-in") {
		t.Fatalf("loopback opt-in failed: err=%v doc=%+v", err, doc)
	}
}

func TestSecurityPolicyZipSlipAndSecretRedaction(t *testing.T) {
	// 1. ZipSlip path traversal archives MUST be rejected before touching installed plugins.
	for _, evilEntry := range []string{"../escape.txt", "nested/../../escape.txt", "/abs/escape.txt"} {
		zipPath := filepath.Join(t.TempDir(), "evil.zip")
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(evilEntry)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("evil"))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
		mgr := pluginmgr.New(dir, "0.1.1", nil)
		if _, err := mgr.ImportZip(context.Background(), zipPath, false); err == nil {
			t.Fatalf("ZipSlip entry %q MUST be rejected", evilEntry)
		}
	}

	// 2. Secret redaction MUST strip raw, URL-encoded, and sibling secrets while leaving normal prose untouched.
	secretA := "demo-alpha-" + "secret-token-01"
	secretB := "demo-beta+" + "sibling/token-02"
	red := redact.New(secretA, secretB)

	leaked := "err api_key=" + secretA + " sibling=demo-beta%2Bsibling%2Ftoken-02 normal=https://go.dev/doc/"
	cleaned := red.Text(leaked)
	if strings.Contains(cleaned, secretA) || strings.Contains(cleaned, "sibling%2Ftoken-02") {
		t.Fatalf("secret leaked after redaction: %q", cleaned)
	}
	if !strings.Contains(cleaned, "https://go.dev/doc/") {
		t.Fatalf("redaction falsely corrupted normal URL: %q", cleaned)
	}
}
