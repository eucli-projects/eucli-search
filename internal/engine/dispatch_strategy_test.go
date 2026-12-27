package engine

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"eucli-search/internal/cooldown"
	"eucli-search/internal/datadir"
	"eucli-search/internal/dispatch"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
)

func TestRaceStrategyReturnsFastestAndCancelsSlow(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	slowStarted := make(chan struct{})
	slowCanceled := make(chan struct{})

	slow := &stubProvider{
		manifest: makeManifest("alpha-slow", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(ctx context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			close(slowStarted)
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				close(slowCanceled)
				return protocol.ExecuteResult{}, &protocol.ProviderError{Category: protocol.ErrCatTimeout, Message: "canceled"}
			case <-timer.C:
				return protocol.ExecuteResult{Items: []protocol.SearchItem{{Title: "Slow", URL: "https://slow.example"}}}, nil
			}
		},
	}
	fast := &stubProvider{
		manifest: makeManifest("beta-fast", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(ctx context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			select {
			case <-slowStarted:
			case <-ctx.Done():
				return protocol.ExecuteResult{}, ctx.Err()
			}
			return protocol.ExecuteResult{Items: []protocol.SearchItem{{Title: "Fast Win", URL: "https://fast.example", Snippet: "won"}}}, nil
		},
	}

	runner := NewRunner([]Provider{slow, fast}, cooldown.New(dir), redact.New(), nil)
	start := time.Now()
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "race test",
		Mode:         registry.ModeGeneral,
		Strategy:     registry.StrategyRace,
		Sources:      2,
		MaxResults:   5,
		Deadline:     3 * time.Second,
		AttemptLimit: 2 * time.Second,
	})
	if resp.Status != StatusOK || len(resp.Results) != 1 || resp.Results[0].Title != "Fast Win" {
		t.Fatalf("expected Fast Win from race, got %+v", resp)
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("race took too long: %v", time.Since(start))
	}
	cancelTimer := time.NewTimer(1 * time.Second)
	defer cancelTimer.Stop()
	select {
	case <-slowCanceled:
	case <-cancelTimer.C:
		t.Fatalf("expected slow sibling provider context to be canceled immediately after fast winner")
	}
}

func TestRaceStrategyWaitsForHealthySiblingWhenFirstFails(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}

	broken := &stubProvider{
		manifest: makeManifest("alpha-broken", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			return protocol.ExecuteResult{}, &protocol.ProviderError{Category: protocol.ErrCatUpstream, Message: "502 bad gateway"}
		},
	}
	backup := &stubProvider{
		manifest: makeManifest("beta-ok", []string{protocol.CapSearch}, []string{"general"}, false),
		fn: func(ctx context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
			timer := time.NewTimer(60 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return protocol.ExecuteResult{}, ctx.Err()
			case <-timer.C:
				return protocol.ExecuteResult{Items: []protocol.SearchItem{{Title: "Backup Win", URL: "https://backup.example"}}}, nil
			}
		},
	}

	runner := NewRunner([]Provider{broken, backup}, cooldown.New(dir), redact.New(), nil)
	resp := runner.Run(context.Background(), RunRequest{
		Query:        "race failover",
		Mode:         registry.ModeGeneral,
		Strategy:     registry.StrategyRace,
		Sources:      2,
		MaxResults:   5,
		Deadline:     3 * time.Second,
		AttemptLimit: 2 * time.Second,
	})
	if resp.Status != StatusOK || len(resp.Results) != 1 || resp.Results[0].Title != "Backup Win" {
		t.Fatalf("expected Backup Win after broken sibling failed, got %+v", resp)
	}
}

func TestRoundRobinRotatesAcrossInvocationsAndFailsOver(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	cursors := dispatch.NewCursorStore(dir)

	var failBeta atomic.Bool
	mk := func(id string) Provider {
		return &stubProvider{
			manifest: makeManifest(id, []string{protocol.CapSearch}, []string{"general"}, false),
			fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
				if id == "beta" && failBeta.Load() {
					return protocol.ExecuteResult{}, &protocol.ProviderError{Category: protocol.ErrCatUpstream, Message: "beta down"}
				}
				return protocol.ExecuteResult{Items: []protocol.SearchItem{{Title: "from-" + id, URL: "https://" + id + ".example"}}}, nil
			},
		}
	}

	runner := NewRunnerWithCursors([]Provider{mk("alpha"), mk("beta"), mk("gamma")}, cooldown.New(dir), cursors, redact.New(), nil)

	wantFirst := []string{"alpha", "beta", "gamma", "alpha"}
	for i, expected := range wantFirst {
		resp := runner.Run(context.Background(), RunRequest{
			Query:          "rr-check",
			Mode:           registry.ModeGeneral,
			Strategy:       registry.StrategyRoundRobin,
			StrategyPreset: "balanced",
			NoTopUp:        true,
			MaxResults:     5,
			Deadline:       3 * time.Second,
		})
		if resp.Status != StatusOK || len(resp.Results) == 0 || resp.Results[0].Title != "from-"+expected {
			t.Fatalf("call %d: expected winner %s, got %+v", i, expected, resp)
		}
		if resp.Routing.StrategyPreset != "balanced" {
			t.Fatalf("expected Routing.StrategyPreset=balanced, got %+v", resp.Routing)
		}
	}

	// Next turn starts at beta; simulate beta down -> must fail over to gamma!
	failBeta.Store(true)
	resp := runner.Run(context.Background(), RunRequest{
		Query:          "rr-failover",
		Mode:           registry.ModeGeneral,
		Strategy:       registry.StrategyRoundRobin,
		StrategyPreset: "balanced",
		NoTopUp:        true,
		MaxResults:     5,
		Deadline:       3 * time.Second,
	})
	if resp.Status != StatusOK || len(resp.Results) == 0 || resp.Results[0].Title != "from-gamma" {
		t.Fatalf("expected failover from beta to gamma, got %+v", resp)
	}
}

func TestCustomPresetPreferredOrderAndStrictAllowlist(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	var called []string
	mk := func(id string, fail bool) Provider {
		return &stubProvider{
			manifest: makeManifest(id, []string{protocol.CapSearch}, []string{"general"}, false),
			fn: func(_ context.Context, _ protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
				called = append(called, id)
				if fail {
					return protocol.ExecuteResult{}, &protocol.ProviderError{Category: protocol.ErrCatUpstream, Message: "down"}
				}
				return protocol.ExecuteResult{Items: []protocol.SearchItem{{Title: "from-" + id, URL: "https://" + id + ".example"}}}, nil
			},
		}
	}

	// Fallback mode (strict=false): preferred=[gamma], alpha & beta append alphabetically as fallback.
	runner := NewRunner([]Provider{mk("alpha", false), mk("beta", false), mk("gamma", true)}, cooldown.New(dir), redact.New(), nil)
	resp := runner.Run(context.Background(), RunRequest{
		Query:              "order test",
		Mode:               registry.ModeGeneral,
		Strategy:           registry.StrategyChain,
		StrategyPreset:     "gamma-first",
		PreferredProviders: []string{"gamma"},
		StrictProviders:    false,
		NoTopUp:            true,
		MaxResults:         5,
		Deadline:           3 * time.Second,
	})
	if resp.Status != StatusOK || len(called) != 2 || called[0] != "gamma" || called[1] != "alpha" {
		t.Fatalf("expected gamma then fallback alpha, got status=%s called=%v", resp.Status, called)
	}

	// Strict mode (strict=true): ONLY gamma allowed; alpha & beta MUST NOT be called!
	called = nil
	respStrict := runner.Run(context.Background(), RunRequest{
		Query:              "strict test",
		Mode:               registry.ModeGeneral,
		Strategy:           registry.StrategyChain,
		StrategyPreset:     "gamma-only",
		PreferredProviders: []string{"gamma"},
		StrictProviders:    true,
		NoTopUp:            true,
		MaxResults:         5,
		Deadline:           3 * time.Second,
	})
	if respStrict.Status != StatusUnavailable || len(called) != 1 || called[0] != "gamma" {
		t.Fatalf("strict mode must never call unlisted providers: status=%s called=%v", respStrict.Status, called)
	}
}
