package engine

import (
	"context"
	"path/filepath"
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
