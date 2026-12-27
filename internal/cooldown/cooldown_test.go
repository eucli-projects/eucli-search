package cooldown

import (
	"path/filepath"
	"testing"
	"time"

	"eucli-search/internal/datadir"
)

func TestCooldownEscalatingLadderAndBucketIsolation(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store := NewWithClock(dir, func() time.Time { return now })

	// Strike 1 on keyed bucket -> 15m cooldown; keyless bucket remains unaffected!
	entry1, err := store.Record("exa", true, "HTTP 429 rate limited")
	if err != nil {
		t.Fatalf("Record strike 1 failed: %v", err)
	}
	if entry1.Strikes != 1 || entry1.Until.Sub(now) != LadderWindows[0] {
		t.Fatalf("unexpected strike 1 entry: %+v", entry1)
	}

	active, _, err := store.IsCooling("exa", true)
	if err != nil || !active {
		t.Fatalf("expected keyed bucket to be cooling, got active=%v err=%v", active, err)
	}
	keylessActive, _, err := store.IsCooling("exa", false)
	if err != nil || keylessActive {
		t.Fatalf("keyless bucket must stay isolated from keyed bucket, got active=%v err=%v", keylessActive, err)
	}

	// Strike 2 escalates window to LadderWindows[1] (1h).
	entry2, err := store.Record("exa", true, "HTTP 429 again")
	if err != nil {
		t.Fatalf("Record strike 2 failed: %v", err)
	}
	if entry2.Strikes != 2 || entry2.Until.Sub(now) != LadderWindows[1] {
		t.Fatalf("expected strike 2 window %v, got %+v", LadderWindows[1], entry2)
	}

	// Reload from disk via a second Store instance (simulating another process).
	now = now.Add(LadderWindows[1] + time.Second)
	store2 := NewWithClock(dir, func() time.Time { return now })
	stillCooling, _, err := store2.IsCooling("exa", true)
	if err != nil || stillCooling {
		t.Fatalf("cooldown should expire after window elapses, got active=%v err=%v", stillCooling, err)
	}
}

func TestCooldownClearTargetAndAll(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store := NewWithClock(dir, func() time.Time { return now })

	if _, err := store.Record("tavily", true, "429"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Record("exa", false, "429"); err != nil {
		t.Fatal(err)
	}

	removed, err := store.Clear("tavily")
	if err != nil || removed != 1 {
		t.Fatalf("Clear(tavily) got removed=%d err=%v", removed, err)
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].PluginID != "exa" {
		t.Fatalf("expected only exa remaining, got %+v err=%v", list, err)
	}

	removedAll, err := store.Clear("")
	if err != nil || removedAll != 1 {
		t.Fatalf("Clear all got removed=%d err=%v", removedAll, err)
	}
}
