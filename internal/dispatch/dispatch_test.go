package dispatch

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"eucli-search/internal/datadir"
	"eucli-search/internal/registry"
)

func TestValidateNameAndProfile(t *testing.T) {
	validNames := []string{"cost-first", "fast_race", "rr01", "cn-priority"}
	for _, name := range validNames {
		if err := ValidateName(name); err != nil {
			t.Fatalf("expected valid strategy name %q, got %v", name, err)
		}
	}

	invalidNames := []string{"", " ", "fused", "chain", "race", "round-robin", "single", "BadName", "-lead", "has space", "a/b"}
	for _, name := range invalidNames {
		if err := ValidateName(name); err == nil {
			t.Fatalf("expected invalid/reserved strategy name %q to be rejected", name)
		}
	}

	good := Profile{
		Description: "省钱优先",
		Strategy:    string(registry.StrategyChain),
		Providers:   []string{"deepseek", "anysearch"},
		Strict:      false,
		Sources:     2,
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("expected valid profile, got %v", err)
	}

	badCases := []struct {
		name string
		prof Profile
	}{
		{"empty strategy", Profile{Strategy: ""}},
		{"unknown strategy", Profile{Strategy: "magic"}},
		{"strict without providers", Profile{Strategy: string(registry.StrategyChain), Strict: true}},
		{"duplicate providers", Profile{Strategy: string(registry.StrategyChain), Providers: []string{"deepseek", "deepseek"}}},
		{"bad provider id", Profile{Strategy: string(registry.StrategyChain), Providers: []string{"../evil"}}},
		{"negative sources", Profile{Strategy: string(registry.StrategyRace), Sources: -1}},
	}
	for _, tc := range badCases {
		if err := tc.prof.Validate(); err == nil {
			t.Fatalf("case %q: expected validation error, got nil", tc.name)
		}
	}
}

func TestResolvePlanPrecedence(t *testing.T) {
	profiles := map[string]Profile{
		"cost-first": {Strategy: string(registry.StrategyChain), Providers: []string{"deepseek", "anysearch"}},
		"news-race":  {Strategy: string(registry.StrategyRace), Providers: []string{"tavily", "deepseek"}, Sources: 2},
		"rr-pool":    {Strategy: string(registry.StrategyRoundRobin), Providers: []string{"anysearch", "deepseek", "tavily"}},
	}
	modeBindings := map[string]string{
		"news": "news-race",
	}

	// 1. Explicit CLI preset overrides mode binding & default.
	plan, err := ResolvePlan(ResolveInput{
		RequestedStrategy: "rr-pool",
		ResolvedMode:      registry.ModeNews,
		DefaultStrategy:   "cost-first",
		ModeStrategies:    modeBindings,
		Profiles:          profiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Algorithm != registry.StrategyRoundRobin || plan.PresetName != "rr-pool" {
		t.Fatalf("expected rr-pool/round-robin, got %+v", plan)
	}

	// 2. Explicit CLI built-in algorithm overrides mode binding & default.
	plan, err = ResolvePlan(ResolveInput{
		RequestedStrategy: "single",
		ResolvedMode:      registry.ModeNews,
		DefaultStrategy:   "cost-first",
		ModeStrategies:    modeBindings,
		Profiles:          profiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Algorithm != registry.StrategySingle || plan.PresetName != "" {
		t.Fatalf("expected builtin single, got %+v", plan)
	}

	// 3. Mode binding beats global default.
	plan, err = ResolvePlan(ResolveInput{
		ResolvedMode:    registry.ModeNews,
		DefaultStrategy: "cost-first",
		ModeStrategies:  modeBindings,
		Profiles:        profiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Algorithm != registry.StrategyRace || plan.PresetName != "news-race" || plan.Sources != 2 {
		t.Fatalf("expected mode binding news-race, got %+v", plan)
	}

	// 4. Global default preset beats mode builtin default.
	plan, err = ResolvePlan(ResolveInput{
		ResolvedMode:    registry.ModeGeneral,
		DefaultStrategy: "cost-first",
		ModeStrategies:  modeBindings,
		Profiles:        profiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Algorithm != registry.StrategyChain || plan.PresetName != "cost-first" {
		t.Fatalf("expected global default cost-first, got %+v", plan)
	}

	// 5. Fallback to mode authoritative default when nothing configured.
	plan, err = ResolvePlan(ResolveInput{
		ResolvedMode: registry.ModeGeneral,
		Profiles:     profiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Algorithm != registry.StrategyFused || plan.PresetName != "" {
		t.Fatalf("expected mode default fused, got %+v", plan)
	}

	// 6. Unknown strategy fails fast.
	if _, err := ResolvePlan(ResolveInput{RequestedStrategy: "no-such-preset", ResolvedMode: registry.ModeGeneral, Profiles: profiles}); err == nil {
		t.Fatalf("expected error for unknown strategy preset")
	}
}

func TestOrderIDsStrictVsFallback(t *testing.T) {
	available := []string{"anysearch", "deepseek", "jina", "tavily"}

	// Fallback mode: preferred first in exact order, remaining appended alphabetically.
	ordered, warnings := OrderIDs(available, []string{"tavily", "missing-one", "deepseek"}, false)
	want := []string{"tavily", "deepseek", "anysearch", "jina"}
	if !equalStrings(ordered, want) {
		t.Fatalf("fallback order mismatch: got %v, want %v", ordered, want)
	}
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for missing-one, got %v", warnings)
	}

	// Strict mode: only listed allowlist providers kept.
	ordered, warnings = OrderIDs(available, []string{"tavily", "deepseek"}, true)
	wantStrict := []string{"tavily", "deepseek"}
	if !equalStrings(ordered, wantStrict) || len(warnings) != 0 {
		t.Fatalf("strict order mismatch: got %v warnings=%v", ordered, warnings)
	}
}

func TestCursorStoreBoundedNoBloatAndConcurrency(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	cs := NewCursorStoreWithClock(dir, func() time.Time { return now })

	// 200 sequential advances MUST cycle 0,1,2 and stay O(1) bounded on disk!
	for i := 0; i < 200; i++ {
		off, err := cs.NextOffset("preset:rr-cost", 3)
		if err != nil {
			t.Fatalf("step %d failed: %v", i, err)
		}
		if off != i%3 {
			t.Fatalf("step %d: expected offset %d, got %d", i, i%3, off)
		}
	}
	info, err := os.Stat(dir.DispatchStatePath())
	if err != nil {
		t.Fatalf("expected dispatch state file on disk: %v", err)
	}
	if info.Size() > 512 {
		t.Fatalf("dispatch-state.json bloated to %d bytes after 200 writes (must remain O(1) bounded)", info.Size())
	}

	// Concurrent updates across goroutines MUST remain lossless and never corrupt JSON.
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := cs.NextOffset("preset:concurrent", 4)
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent NextOffset failed: %v", err)
	}

	list, err := cs.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 cursor entries, got %+v err=%v", list, err)
	}

	// Delete removes target cursor cleanly.
	removed, err := cs.Delete("preset:rr-cost")
	if err != nil || !removed {
		t.Fatalf("expected cursor deletion to succeed, removed=%v err=%v", removed, err)
	}
	list, err = cs.List()
	if err != nil || len(list) != 1 || list[0].Scope != "preset:concurrent" {
		t.Fatalf("expected only concurrent cursor left, got %+v err=%v", list, err)
	}

	// Clear wipes all entries.
	n, err := cs.Clear("")
	if err != nil || n != 1 {
		t.Fatalf("expected Clear to remove 1 cursor, got n=%d err=%v", n, err)
	}

	// Corrupt JSON must fail fast (never silently reset!).
	if err := os.WriteFile(dir.DispatchStatePath(), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.List(); err == nil {
		t.Fatalf("expected corrupt dispatch-state.json to fail fast")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
