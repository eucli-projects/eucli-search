package protocol

import (
	"testing"
)

func TestManifestOptionsAndGuideValidation(t *testing.T) {
	base := Manifest{
		ProtocolVersion: VersionV1,
		ID:              "deepseek",
		Name:            "DeepSeek Search",
		Version:         "1.1.0",
		Kind:            KindDeclarative,
		Capabilities:    []string{CapSearch},
		Modes:           []string{"general"},
		Limits:          LimitsSpec{DefaultMaxResults: 10, MaxResults: 50},
		Guide:           "guide.md",
		Options: []OptionSpec{
			{Name: "ori_question", Type: OptionTypeString, Scope: OptionScopeRequest, Description: "原始问题"},
			{Name: "depth", Type: OptionTypeEnum, Enum: []string{"fast", "deep"}, Default: "fast", Description: "模式档位"},
			{Name: "strict", Type: OptionTypeBool, Scope: OptionScopeBoth, Default: "false", Description: "严格模式"},
			{Name: "retries", Type: OptionTypeInt, Scope: OptionScopeConfig, Default: "2", Description: "重试次数"},
		},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid manifest with options+guide failed: %v", err)
	}

	// Traversal guide path MUST fail.
	badGuide := base
	badGuide.Guide = "../secret.md"
	if err := badGuide.Validate(); err == nil {
		t.Fatal("path traversal manifest.guide MUST fail")
	}

	// Duplicate option name MUST fail.
	dupOpt := base
	dupOpt.Options = append(append([]OptionSpec(nil), base.Options...), OptionSpec{
		Name: "ori_question", Type: OptionTypeString, Description: "dup",
	})
	if err := dupOpt.Validate(); err == nil {
		t.Fatal("duplicate option name MUST fail")
	}

	// Enum without values MUST fail.
	badEnum := base
	badEnum.Options = []OptionSpec{{Name: "mode_x", Type: OptionTypeEnum, Description: "missing enum"}}
	if err := badEnum.Validate(); err == nil {
		t.Fatal("enum option without values MUST fail")
	}

	// Unknown option type MUST fail.
	badType := base
	badType.Options = []OptionSpec{{Name: "x", Type: "float64", Description: "bad type"}}
	if err := badType.Validate(); err == nil {
		t.Fatal("unknown option type MUST fail")
	}
}

func TestScopedOptionIsolationCoercionAndValidation(t *testing.T) {
	dsManifest := Manifest{
		ProtocolVersion: VersionV1,
		ID:              "deepseek",
		Name:            "DeepSeek",
		Version:         "1.1.0",
		Kind:            KindDeclarative,
		Capabilities:    []string{CapSearch},
		Modes:           []string{"general"},
		Limits:          LimitsSpec{DefaultMaxResults: 10, MaxResults: 50},
		Options: []OptionSpec{
			{Name: "ori_question", Type: OptionTypeString, Scope: OptionScopeRequest, Description: "原始问题"},
			{Name: "max_chunks", Type: OptionTypeInt, Scope: OptionScopeRequest, Description: "块数"},
			{Name: "strict", Type: OptionTypeBool, Scope: OptionScopeRequest, Description: "严格"},
			{Name: "rank_mode", Type: OptionTypeEnum, Enum: []string{"fast", "deep"}, Description: "排序"},
		},
	}
	tavManifest := Manifest{
		ProtocolVersion: VersionV1,
		ID:              "tavily",
		Name:            "Tavily",
		Version:         "1.1.0",
		Kind:            KindDeclarative,
		Capabilities:    []string{CapSearch},
		Modes:           []string{"general"},
		Limits:          LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
		Options: []OptionSpec{
			{Name: "rank_mode", Type: OptionTypeEnum, Enum: []string{"auto", "strict"}, Description: "排序"},
		},
	}

	raw := map[string]any{
		"ori_question":          "fallback",
		"deepseek.ori_question": "scoped-wins",
		"deepseek.max_chunks":   "4",
		"deepseek.strict":       "true",
		"deepseek.rank_mode":    "deep",
		"tavily.rank_mode":      "strict",
	}

	if err := ValidateScopedOptionsForProviders([]Manifest{dsManifest, tavManifest}, raw); err != nil {
		t.Fatalf("valid multi-provider scoped options failed: %v", err)
	}

	dsResolved, err := ResolveRequestOptions(dsManifest, raw)
	if err != nil {
		t.Fatalf("ResolveRequestOptions(deepseek) failed: %v", err)
	}
	if dsResolved["ori_question"] != "scoped-wins" {
		t.Fatalf("scoped option must override unscoped, got %v", dsResolved["ori_question"])
	}
	if dsResolved["max_chunks"] != 4 {
		t.Fatalf("expected int coercion 4, got %T %v", dsResolved["max_chunks"], dsResolved["max_chunks"])
	}
	if dsResolved["strict"] != true {
		t.Fatalf("expected bool coercion true, got %T %v", dsResolved["strict"], dsResolved["strict"])
	}
	if dsResolved["rank_mode"] != "deep" {
		t.Fatalf("expected deepseek rank_mode=deep, got %v", dsResolved["rank_mode"])
	}

	tavResolved, err := ResolveRequestOptions(tavManifest, raw)
	if err != nil {
		t.Fatalf("ResolveRequestOptions(tavily) failed: %v", err)
	}
	if tavResolved["rank_mode"] != "strict" {
		t.Fatalf("expected tavily rank_mode=strict without deepseek leak, got %v", tavResolved["rank_mode"])
	}
	if _, leaked := tavResolved["max_chunks"]; leaked {
		t.Fatalf("deepseek scoped option leaked into tavily: %+v", tavResolved)
	}

	// Unknown scoped key on a plugin declaring Options MUST fail fast.
	if err := ValidateScopedOptionsForProviders([]Manifest{dsManifest}, map[string]any{"deepseek.nonexistent": "1"}); err == nil {
		t.Fatal("unknown scoped option key MUST fail fast")
	}

	// Invalid enum value MUST fail fast.
	if err := ValidateScopedOptionsForProviders([]Manifest{dsManifest}, map[string]any{"deepseek.rank_mode": "invalid"}); err == nil {
		t.Fatal("invalid enum option value MUST fail fast")
	}

	// Scoped option targeting an uninstalled plugin MUST fail fast.
	if err := ValidateScopedOptionsForProviders([]Manifest{dsManifest}, map[string]any{"ghost.foo": "bar"}); err == nil {
		t.Fatal("scoped option targeting unknown plugin MUST fail fast")
	}
}

func TestSupportedStandardFlagsDerivedFromDeclarativeSpec(t *testing.T) {
	m := Manifest{ID: "demo", Kind: KindDeclarative, Capabilities: []string{CapSearch}}
	spec := &DeclarativeSpec{
		BaseURL: "https://api.example.com",
		Operations: map[string]HTTPOperation{
			CapSearch: {
				Method: "POST",
				Path:   "/search",
				BodyTemplate: map[string]any{
					"query":        "{query}",
					"count":        "$maxResults",
					"need_content": "$includeContent",
					"topic":        "{topic}",
				},
			},
		},
	}
	flags := SupportedStandardFlags(m, spec)
	got := map[string]bool{}
	for _, f := range flags {
		got[f] = true
	}
	for _, want := range []string{"-n/--max-results", "--include-content", "--topic"} {
		if !got[want] {
			t.Fatalf("expected derived standard flag %q in %v", want, flags)
		}
	}
	if got["--country"] {
		t.Fatalf("unmapped flag --country must not appear in %v", flags)
	}
}
