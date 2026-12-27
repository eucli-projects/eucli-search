package localfetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocalFetchBlocksLoopbackByDefaultAndAllowsExplicitOptIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Go Guide</title><style>.x{color:red}</style></head><body><script>alert(1)</script><main><h1>Effective Go</h1><p>Write clear modular Go code.</p></main></body></html>`))
	}))
	defer srv.Close()

	// Default private-network guard MUST reject loopback URLs.
	_, err := Fetch(context.Background(), Request{
		URL:                 srv.URL,
		Timeout:             5 * time.Second,
		MaxChars:            5000,
		AllowPrivateNetwork: false,
	})
	if err == nil {
		t.Fatal("expected SSRF private-network guard to reject loopback URL by default")
	}

	// Explicit AllowPrivateNetwork=true extracts clean title and text without script/style noise.
	doc, err := Fetch(context.Background(), Request{
		URL:                 srv.URL,
		Timeout:             5 * time.Second,
		MaxChars:            5000,
		AllowPrivateNetwork: true,
	})
	if err != nil {
		t.Fatalf("Fetch with opt-in failed: %v", err)
	}
	if doc.Title != "Go Guide" {
		t.Fatalf("unexpected title: %q", doc.Title)
	}
	if !strings.Contains(doc.Content, "Effective Go") || !strings.Contains(doc.Content, "Write clear modular Go code.") {
		t.Fatalf("missing main text in extracted content: %q", doc.Content)
	}
	if strings.Contains(doc.Content, "alert(1)") || strings.Contains(doc.Content, "color:red") {
		t.Fatalf("script/style leaked into extracted content: %q", doc.Content)
	}
}

func TestLocalFetchDetectsSPAShellAndTruncatesUTF8Safely(t *testing.T) {
	spaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>App</title></head><body><div id="root"></div><noscript>Please enable JavaScript to continue.</noscript><script src="/app.js"></script></body></html>`))
	}))
	defer spaSrv.Close()

	doc, err := Fetch(context.Background(), Request{
		URL:                 spaSrv.URL,
		Timeout:             5 * time.Second,
		MaxChars:            5000,
		AllowPrivateNetwork: true,
	})
	if err != nil {
		t.Fatalf("Fetch SPA page failed: %v", err)
	}
	if !doc.SPAShell {
		t.Fatalf("expected SPA shell detection to flag thin client-rendered page, got %+v", doc)
	}

	longSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(strings.Repeat("中文测试内容", 50)))
	}))
	defer longSrv.Close()

	truncDoc, err := Fetch(context.Background(), Request{
		URL:                 longSrv.URL,
		Timeout:             5 * time.Second,
		MaxChars:            20,
		AllowPrivateNetwork: true,
	})
	if err != nil {
		t.Fatalf("Fetch long text failed: %v", err)
	}
	if !truncDoc.Truncated || len([]rune(truncDoc.Content)) > 20 {
		t.Fatalf("expected UTF-8 safe truncation <= 20 runes, got truncated=%v len=%d", truncDoc.Truncated, len([]rune(truncDoc.Content)))
	}
}

func TestLiteralPrivateAndResolvedIPGuardSemantics(t *testing.T) {
	// Literal private / loopback / link-local / local TLD hosts MUST be blocked.
	for _, blocked := range []string{"localhost", "api.localhost", "printer.local", "service.internal", "intranet", "127.0.0.1", "10.0.0.1", "192.168.1.5", "169.254.169.254", "::1", "fdfe:dcba:9876::12"} {
		if err := guardLiteralHost(blocked); err == nil {
			t.Fatalf("expected literal host %q to be blocked", blocked)
		}
	}
	// Public domain names pass literal check.
	if err := guardLiteralHost("example.com"); err != nil {
		t.Fatalf("public domain example.com should pass literal guard: %v", err)
	}
	// Resolved DNS IPs: loopback & link-local (cloud metadata) MUST still be blocked,
	// while TUN Fake-IP / ULA (fdfe:dcba:9876::12) for a public domain MUST NOT false-positive.
	if err := guardResolvedIP("example.com", "127.0.0.1"); err == nil {
		t.Fatal("DNS rebinding to 127.0.0.1 must be blocked")
	}
	if err := guardResolvedIP("example.com", "169.254.169.254"); err == nil {
		t.Fatal("DNS rebinding to cloud metadata 169.254.169.254 must be blocked")
	}
	if err := guardResolvedIP("example.com", "fdfe:dcba:9876::12"); err != nil {
		t.Fatalf("TUN Fake-IP ULA for public domain example.com should be permitted: %v", err)
	}
}
