package registry

import "testing"

func TestModeTableSingleSourceOfTruth(t *testing.T) {
	all := AllModes()
	expected := []Mode{ModeGeneral, ModeNews, ModeAcademic, ModeScholar, ModeCommunity, ModeExtract, ModeDeep}
	if len(all) != len(expected) {
		t.Fatalf("expected %d modes, got %d", len(expected), len(all))
	}
	for _, m := range expected {
		spec, ok := Lookup(m)
		if !ok {
			t.Fatalf("mode %q missing from authoritative table", m)
		}
		if spec.AttemptBudget <= 0 || spec.Deadline <= 0 {
			t.Fatalf("mode %q has non-positive budgets", m)
		}
		if m == ModeDeep && spec.AutoEligible {
			t.Fatal("deep mode must NEVER be auto-eligible")
		}
	}
}

func TestDeterministicAutoRouting(t *testing.T) {
	cases := []struct {
		name      string
		requested Mode
		input     string
		timeRange string
		wantMode  Mode
		wantFresh string
	}{
		{name: "absolute url routes to extract", requested: ModeAuto, input: "https://go.dev/doc/effective_go", wantMode: ModeExtract},
		{name: "arxiv query routes to academic", requested: ModeAuto, input: "arxiv sparse autoencoder interpretability", wantMode: ModeAcademic},
		{name: "scholar query routes to scholar", requested: ModeAuto, input: "google scholar citation count attention is all you need", wantMode: ModeScholar},
		{name: "zhihu query routes to community", requested: ModeAuto, input: "知乎 AI Agent 工程实践 真实体验", wantMode: ModeCommunity},
		{name: "breaking news infers day freshness", requested: ModeAuto, input: "breaking news Go release today", wantMode: ModeNews, wantFresh: "day"},
		{name: "explicit time range suppresses inferred freshness", requested: ModeAuto, input: "latest news AI today", timeRange: "month", wantMode: ModeNews, wantFresh: ""},
		{name: "ordinary query routes to general", requested: ModeAuto, input: "golang context cancel best practices", wantMode: ModeGeneral},
		{name: "explicit deep mode honored", requested: ModeDeep, input: "golang context cancel", wantMode: ModeDeep},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Route(tc.requested, tc.input, tc.timeRange)
			if got.ResolvedMode != tc.wantMode {
				t.Fatalf("Route(%q, %q) = %q, want %q (reason=%q)", tc.requested, tc.input, got.ResolvedMode, tc.wantMode, got.Reason)
			}
			if got.FreshnessHint != tc.wantFresh {
				t.Fatalf("FreshnessHint = %q, want %q", got.FreshnessHint, tc.wantFresh)
			}
		})
	}
}
