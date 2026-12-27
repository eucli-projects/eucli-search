package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eucli-search/internal/cooldown"
	"eucli-search/internal/datadir"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
)

func TestExtractFallsBackFromSPAShellToExternalPlugin(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	spaLocal := func(_ context.Context, targetURL string, _ time.Duration, _ int, _ bool) (protocol.ExtractDocument, error) {
		return protocol.ExtractDocument{
			URL:      targetURL,
			Title:    "SPA Shell",
			Content:  "Loading...",
			SPAShell: true,
		}, nil
	}

	extPlugin := &stubProvider{
		manifest: makeManifest("firecrawl", []string{protocol.CapExtract}, []string{"extract"}, false),
		fn: func(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{
				Document: &protocol.ExtractDocument{
					URL:     req.URL,
					Title:   "Rendered Article",
					Content: "Full markdown article content from external extractor.",
				},
			}, nil
		},
	}

	runner := NewRunner([]Provider{extPlugin}, cd, redact.New(), spaLocal)
	resp := runner.Run(context.Background(), RunRequest{
		URL:          "https://spa.example/post",
		Mode:         registry.ModeExtract,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if resp.Status != StatusOK || resp.Document == nil || resp.Document.Title != "Rendered Article" {
		t.Fatalf("expected fallback to external extractor, got %+v", resp)
	}
	if len(resp.Attempts) != 2 || resp.Attempts[0].Provider != "local-fetch" || resp.Attempts[1].Provider != "firecrawl" {
		t.Fatalf("unexpected extract fallback attempts: %+v", resp.Attempts)
	}

	// Without any external extract plugin, SPA shell returns degraded status with uncertainty note.
	runnerNoPlugin := NewRunner(nil, cd, redact.New(), spaLocal)
	degraded := runnerNoPlugin.Run(context.Background(), RunRequest{
		URL:          "https://spa.example/post",
		Mode:         registry.ModeExtract,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if degraded.Status != StatusDegraded || len(degraded.Uncertainty) == 0 {
		t.Fatalf("expected degraded status with uncertainty when only SPA shell available, got %+v", degraded)
	}
}

func TestAutoModeURLRoutesToExtractAndForwardsURLToExternalPlugin(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	failLocal := func(_ context.Context, _ string, _ time.Duration, _ int, _ bool) (protocol.ExtractDocument, error) {
		return protocol.ExtractDocument{}, &protocol.ProviderError{Category: protocol.ErrCatUpstream, Message: "local blocked"}
	}

	var seenURL string
	extPlugin := &stubProvider{
		manifest: makeManifest("tavily", []string{protocol.CapExtract}, []string{"extract"}, false),
		fn: func(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			seenURL = req.URL
			return protocol.ExecuteResult{
				Document: &protocol.ExtractDocument{
					URL:     req.URL,
					Title:   "Auto Routed Page",
					Content: "Extracted via auto URL routing.",
				},
			}, nil
		},
	}

	runner := NewRunner([]Provider{extPlugin}, cd, redact.New(), failLocal)
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "https://docs.example/auto-page",
		Mode:         registry.ModeAuto,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if resp.Status != StatusOK || resp.Operation != protocol.CapExtract {
		t.Fatalf("expected auto URL route to succeed via extract plugin, got %+v", resp)
	}
	if seenURL != "https://docs.example/auto-page" {
		t.Fatalf("external extract plugin received empty/wrong URL %q", seenURL)
	}
}

func TestAutoModeForwardsResolvedModeAndDoesNotClashWithExplicitDates(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	var seenReqs []protocol.ExecuteRequest
	prov := &stubProvider{
		manifest: makeManifest("tavily", []string{protocol.CapSearch}, []string{"general", "news", "academic"}, false),
		fn: func(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			seenReqs = append(seenReqs, req)
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{{Title: "ok", URL: "https://example.com/1", Snippet: "s"}},
			}, nil
		},
	}

	runner := NewRunner([]Provider{prov}, cd, redact.New(), nil)

	// Case 1: auto mode news query MUST forward resolved mode "news" (not "auto") and freshnessHint "day".
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "latest news about AI today",
		Mode:         registry.ModeAuto,
		MaxResults:   3,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if resp.Status != StatusOK || len(seenReqs) != 1 {
		t.Fatalf("case 1 failed: %+v", resp)
	}
	if seenReqs[0].Mode != string(registry.ModeNews) {
		t.Fatalf("expected resolved mode %q forwarded to provider, got %q", registry.ModeNews, seenReqs[0].Mode)
	}
	if seenReqs[0].TimeRange != "day" {
		t.Fatalf("expected freshnessHint day when no explicit date bounds, got %q", seenReqs[0].TimeRange)
	}

	// Case 2: auto mode news query WITH explicit --start-date MUST NOT inject TimeRange (would conflict with start_date).
	seenReqs = nil
	resp2 := runner.Run(context.Background(), RunRequest{
		Query:        "latest news about AI today",
		Mode:         registry.ModeAuto,
		StartDate:    "2026-01-01",
		EndDate:      "2026-06-01",
		MaxResults:   3,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if resp2.Status != StatusOK || len(seenReqs) != 1 {
		t.Fatalf("case 2 failed: %+v", resp2)
	}
	if seenReqs[0].TimeRange != "" {
		t.Fatalf("explicit start/end date MUST suppress auto freshnessHint TimeRange, got %q", seenReqs[0].TimeRange)
	}
}

func TestExtractExternalPluginHonorsMaxOutputChars(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	longText := strings.Repeat("中文正文段落内容测试", 50) // 500 runes
	extPlugin := &stubProvider{
		manifest: makeManifest("tavily", []string{protocol.CapExtract}, []string{"extract"}, false),
		fn: func(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{
				Document: &protocol.ExtractDocument{
					URL:     req.URL,
					Title:   "Long Doc",
					Content: longText,
				},
			}, nil
		},
	}

	runner := NewRunner([]Provider{extPlugin}, cd, redact.New(), nil)
	resp := runner.Run(context.Background(), RunRequest{
		URL:             "https://docs.example/long",
		Mode:            registry.ModeExtract,
		PinnedProviders: []string{"tavily"},
		MaxOutputChars:  120,
		Deadline:        5 * time.Second,
		AttemptLimit:    3 * time.Second,
	})
	if resp.Status != StatusOK || resp.Document == nil {
		t.Fatalf("extract failed: %+v", resp)
	}
	if len([]rune(resp.Document.Content)) > 120 {
		t.Fatalf("external extract document exceeded MaxOutputChars=120: got %d runes", len([]rune(resp.Document.Content)))
	}
	if !resp.Truncated || !resp.Document.Truncated {
		t.Fatalf("expected Truncated=true on both response and document, got resp=%v doc=%v", resp.Truncated, resp.Document.Truncated)
	}
}
