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

func TestSecurityPolicySSRFResolvedIPAndTUNFakeIP(t *testing.T) {
	// High-risk literal private / loopback / link-local / ULA / intranet hosts MUST be blocked.
	for _, blocked := range []string{
		"localhost", "api.localhost", "printer.local", "service.internal", "router.lan", "intranet",
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.5", "169.254.169.254", "0.0.0.0",
		"::1", "::", "fc00::1", "fe80::1", "fdfe:dcba:9876::12",
	} {
		if err := guardLiteralHost(blocked); err == nil {
			t.Fatalf("expected literal host %q to be blocked", blocked)
		}
	}
	// Normal public domains pass literal check.
	for _, allowed := range []string{"example.com", "go.dev", "api.tavily.com"} {
		if err := guardLiteralHost(allowed); err != nil {
			t.Fatalf("public domain %q should pass literal guard: %v", allowed, err)
		}
	}
	// Resolved DNS IPs: loopback, link-local (cloud metadata), unspecified, and multicast MUST be blocked.
	for _, badIP := range []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1"} {
		if err := guardResolvedIP("example.com", badIP); err == nil {
			t.Fatalf("DNS rebinding to %s must be blocked", badIP)
		}
	}
	// Normal public IPs and TUN Fake-IP ULA (fdfe:dcba:9876::12) for public domains MUST NOT false-positive.
	for _, okIP := range []string{"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946", "fdfe:dcba:9876::12"} {
		if err := guardResolvedIP("example.com", okIP); err != nil {
			t.Fatalf("resolved IP %s for public domain example.com should be permitted: %v", okIP, err)
		}
	}
}
