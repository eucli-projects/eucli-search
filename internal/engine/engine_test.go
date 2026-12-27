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

type stubProvider struct {
	manifest protocol.Manifest
	keys     []string
	baseURL  string
	fn       func(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error)
}

func (s *stubProvider) Manifest() protocol.Manifest { return s.manifest }
func (s *stubProvider) Keys() []string              { return s.keys }
func (s *stubProvider) BaseURL() string             { return s.baseURL }
func (s *stubProvider) Execute(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
	return s.fn(ctx, req)
}

func makeManifest(id string, caps, modes []string, reqKey bool) protocol.Manifest {
	return protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              id,
		Name:            id,
		Version:         "1.0.0",
		Kind:            protocol.KindDeclarative,
		Capabilities:    caps,
		Modes:           modes,
		Auth:            protocol.AuthSpec{Required: reqKey, AllowAnonymous: !reqKey},
		Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
}

func TestFusedRRFConsensusAndStragglerCap(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	// Shared URL returned by both fastA (#2) and fastB (#1) MUST outrank single-source URLs via RRF!
	fastA := &stubProvider{
		manifest: makeManifest("fast-a", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{
					{Title: "Only A", URL: "https://example.com/a", Snippet: "from A"},
					{Title: "Shared Consensus", URL: "https://example.com/shared/", Snippet: "from A"},
				},
			}, nil
		},
	}
	fastB := &stubProvider{
		manifest: makeManifest("fast-b", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{
					{Title: "Shared Consensus", URL: "https://example.com/shared", Snippet: "from B"},
					{Title: "Only B", URL: "https://example.com/b", Snippet: "from B"},
				},
			}, nil
		},
	}
	slowC := &stubProvider{
		manifest: makeManifest("slow-c", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(ctx context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return protocol.ExecuteResult{}, &protocol.ProviderError{Category: protocol.ErrCatTimeout, Message: "timed out"}
			case <-timer.C:
				return protocol.ExecuteResult{}, nil
			}
		},
	}

	runner := NewRunner([]Provider{fastA, fastB, slowC}, cd, redact.New(), nil)
	start := time.Now()
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "consensus test",
		Mode:         registry.ModeGeneral,
		Strategy:     registry.StrategyFused,
		Sources:      3,
		MaxResults:   5,
		Deadline:     3 * time.Second,
		AttemptLimit: 2 * time.Second,
		StragglerCap: 120 * time.Millisecond,
	})
	elapsed := time.Since(start)

	if resp.Status != StatusOK {
		t.Fatalf("expected status ok, got %+v", resp)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("straggler cap failed to cut off slow provider promptly: elapsed=%v", elapsed)
	}
	if len(resp.Results) < 3 {
		t.Fatalf("expected 3 deduped results, got %+v", resp.Results)
	}
	if resp.Results[0].Title != "Shared Consensus" || len(resp.Results[0].Sources) != 2 {
		t.Fatalf("expected Shared Consensus ranked #1 with 2 sources, got %+v", resp.Results[0])
	}
	if len(resp.TimedOut) != 1 || resp.TimedOut[0] != "slow-c" {
		t.Fatalf("expected slow-c recorded in timedOut, got %+v", resp.TimedOut)
	}
}

func TestKeyRotationCooldownAndSecretRedaction(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	tok0 := "demo-" + "first-aaaa"
	tok1 := "demo-" + "second-bbbb"

	calls := 0
	p1 := &stubProvider{
		manifest: makeManifest("tavily", []string{protocol.CapSearch}, []string{"general"}, true),
		keys:     []string{tok0, tok1},
		fn: func(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			calls++
			if req.APIKey == tok0 {
				return protocol.ExecuteResult{}, &protocol.ProviderError{
					Category: protocol.ErrCatAuth,
					Message:  "rejected token " + tok0 + " and sibling " + tok1,
				}
			}
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{{Title: "Key1 Success", URL: "https://ok.example/1", Snippet: "ok"}},
			}, nil
		},
	}

	runner := NewRunner([]Provider{p1}, cd, redact.New(tok0, tok1), nil)
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "key rotation",
		Mode:         registry.ModeGeneral,
		Strategy:     registry.StrategyChain,
		MaxResults:   5,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if resp.Status != StatusOK || calls != 2 || len(resp.Attempts) != 2 {
		t.Fatalf("expected 2 attempts with key rotation success, got status=%s calls=%d attempts=%+v", resp.Status, calls, resp.Attempts)
	}
	if resp.Attempts[0].KeyIndex == nil || *resp.Attempts[0].KeyIndex != 0 || resp.Attempts[1].KeyIndex == nil || *resp.Attempts[1].KeyIndex != 1 {
		t.Fatalf("expected keyIndex 0 then 1, got %+v", resp.Attempts)
	}
	if strings.Contains(resp.Attempts[0].Error, tok0) || strings.Contains(resp.Attempts[0].Error, tok1) {
		t.Fatalf("attempt error leaked secret key: %q", resp.Attempts[0].Error)
	}
}

func TestChainTopUpAndPinnedProviderIsolation(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	thin := &stubProvider{
		manifest: makeManifest("thin-eng", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{{Title: "Only One", URL: "https://example.com/1"}},
			}, nil
		},
	}
	backupCalled := false
	backup := &stubProvider{
		manifest: makeManifest("backup-eng", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			backupCalled = true
			return protocol.ExecuteResult{
				Items: []protocol.SearchItem{
					{Title: "Only One", URL: "https://example.com/1"},
					{Title: "TopUp Two", URL: "https://example.com/2"},
					{Title: "TopUp Three", URL: "https://example.com/3"},
				},
			}, nil
		},
	}

	runner := NewRunner([]Provider{thin, backup}, cd, redact.New(), nil)

	// 1. Chain mode asks for 6 results; thin returns 1 (<50%) -> auto top-up pulls from backup!
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "topup",
		Mode:         registry.ModeGeneral,
		Strategy:     registry.StrategyChain,
		MaxResults:   6,
		Deadline:     5 * time.Second,
		AttemptLimit: 3 * time.Second,
	})
	if !backupCalled || len(resp.Results) != 3 {
		t.Fatalf("expected top-up to engage backup and return 3 unique results, backupCalled=%v results=%+v", backupCalled, resp.Results)
	}

	// 2. Explicit pinned provider `-p thin-eng` MUST NOT call backup even when results are thin!
	backupCalled = false
	pinnedResp := runner.Run(context.Background(), RunRequest{
		Query:           "pinned",
		Mode:            registry.ModeGeneral,
		Strategy:        registry.StrategyChain,
		PinnedProviders: []string{"thin-eng"},
		MaxResults:      6,
		Deadline:        5 * time.Second,
		AttemptLimit:    3 * time.Second,
	})
	if backupCalled || len(pinnedResp.Results) != 1 {
		t.Fatalf("pinned provider must not spill over to unpinned backup: backupCalled=%v results=%+v", backupCalled, pinnedResp.Results)
	}
}
