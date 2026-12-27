package tests

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"eucli-search/internal/cooldown"
	"eucli-search/internal/datadir"
	"eucli-search/internal/engine"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/localfetch"
	"eucli-search/internal/pluginexec"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
)

type captureProvider struct {
	manifest protocol.Manifest
	seen     []protocol.ExecuteRequest
	docText  string
}

func (c *captureProvider) Manifest() protocol.Manifest { return c.manifest }
func (c *captureProvider) Keys() []string              { return nil }
func (c *captureProvider) BaseURL() string             { return "" }
func (c *captureProvider) Execute(_ context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
	c.seen = append(c.seen, req)
	if req.Operation == protocol.CapExtract {
		content := c.docText
		if content == "" {
			content = "Extracted body for " + req.URL
		}
		return protocol.ExecuteResult{
			Document: &protocol.ExtractDocument{
				URL:     req.URL,
				Title:   "Captured Doc",
				Content: content,
			},
		}, nil
	}
	text := c.docText
	if text == "" {
		text = "Snippet for " + req.Query
	}
	return protocol.ExecuteResult{
		Items: []protocol.SearchItem{
			{Title: "Hit 1", URL: "https://example.com/1", Snippet: text, Content: text},
			{Title: "Hit 2", URL: "https://example.com/2", Snippet: text, Content: text},
		},
	}, nil
}

// TestContractEngineDispatchInvariantsMatrix verifies universal protocol invariants across all
// modes, query archetypes, and date-filter combinations:
//  1. Providers NEVER receive empty or raw "auto" mode — always concrete ResolvedMode.
//  2. Extract operations ALWAYS forward non-empty URL with empty Query.
//  3. Explicit StartDate/EndDate NEVER clash with auto-synthesized TimeRange freshnessHint.
func TestContractEngineDispatchInvariantsMatrix(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "inv-data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)

	allModes := []string{"general", "news", "academic", "scholar", "community", "extract", "deep"}
	archetypes := []struct {
		name  string
		mode  registry.Mode
		query string
		url   string
	}{
		{"auto-general", registry.ModeAuto, "Go compiler optimization", ""},
		{"auto-news-fresh", registry.ModeAuto, "latest news about AI today", ""},
		{"auto-academic", registry.ModeAuto, "arxiv transformer architecture", ""},
		{"auto-scholar", registry.ModeAuto, "google scholar citation count", ""},
		{"auto-community", registry.ModeAuto, "知乎 机械键盘 评价怎么样", ""},
		{"auto-url", registry.ModeAuto, "https://docs.example/page", ""},
		{"explicit-general", registry.ModeGeneral, "Go generics", ""},
		{"explicit-news", registry.ModeNews, "latest releases", ""},
		{"explicit-academic", registry.ModeAcademic, "quantum error correction", ""},
		{"explicit-scholar", registry.ModeScholar, "attention is all you need", ""},
		{"explicit-community", registry.ModeCommunity, "editor recommendations", ""},
		{"explicit-deep", registry.ModeDeep, "distributed consensus survey", ""},
		{"explicit-extract", registry.ModeExtract, "", "https://docs.example/spec"},
	}

	dateCombos := []struct {
		name      string
		startDate string
		endDate   string
		timeRange string
	}{
		{"no-dates", "", "", ""},
		{"start-only", "2026-01-01", "", ""},
		{"end-only", "", "2026-12-31", ""},
		{"start-and-end", "2026-01-01", "2026-12-31", ""},
		{"explicit-range", "", "", "week"},
	}

	for _, arch := range archetypes {
		for _, dc := range dateCombos {
			prov := &captureProvider{
				manifest: protocol.Manifest{
					ProtocolVersion: protocol.VersionV1,
					ID:              "omni",
					Name:            "Omni",
					Version:         "1.0.0",
					Kind:            protocol.KindDeclarative,
					Capabilities:    []string{protocol.CapSearch, protocol.CapExtract},
					Modes:           allModes,
					Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
				},
			}
			runner := engine.NewRunner([]engine.Provider{prov}, cd, redact.New(), nil)
			resp := runner.Run(context.Background(), engine.RunRequest{
				Query:        arch.query,
				URL:          arch.url,
				Mode:         arch.mode,
				StartDate:    dc.startDate,
				EndDate:      dc.endDate,
				TimeRange:    dc.timeRange,
				MaxResults:   3,
				Deadline:     5 * time.Second,
				AttemptLimit: 3 * time.Second,
			})
			if resp.Status != engine.StatusOK || len(prov.seen) != 1 {
				t.Fatalf("[%s/%s] expected OK with 1 provider dispatch, got status=%s seen=%d", arch.name, dc.name, resp.Status, len(prov.seen))
			}
			got := prov.seen[0]
			if got.Mode == "" || got.Mode == string(registry.ModeAuto) || got.Mode != string(resp.Routing.ResolvedMode) {
				t.Fatalf("[%s/%s] concrete resolved mode invariant violated: got=%q resolved=%q", arch.name, dc.name, got.Mode, resp.Routing.ResolvedMode)
			}
			if got.Operation == protocol.CapExtract {
				if strings.TrimSpace(got.URL) == "" || got.Query != "" {
					t.Fatalf("[%s/%s] extract input invariant violated: url=%q query=%q", arch.name, dc.name, got.URL, got.Query)
				}
			} else if strings.TrimSpace(got.Query) == "" {
				t.Fatalf("[%s/%s] search input invariant violated: empty query", arch.name, dc.name)
			}
			if (dc.startDate != "" || dc.endDate != "") && dc.timeRange == "" && got.TimeRange != "" {
				t.Fatalf("[%s/%s] date mutual-exclusion invariant violated: explicit dates but TimeRange=%q", arch.name, dc.name, got.TimeRange)
			}
		}
	}
}

// TestContractDeclarativeOverridePrecedenceMatrix verifies across BOTH POST bodyTemplates and
// GET queryParams that explicit CLI flags always beat modeOverrides while static defaults yield.
func TestContractDeclarativeOverridePrecedenceMatrix(t *testing.T) {
	var lastMethod string
	var lastQuery map[string]string
	var lastBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastQuery = map[string]string{}
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				lastQuery[k] = vals[0]
			}
		}
		lastBody = nil
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"ok","url":"https://example.com","snippet":"s"}]}`))
	}))
	defer srv.Close()

	manifest := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              "prec",
		Name:            "Precedence",
		Version:         "1.0.0",
		Kind:            protocol.KindDeclarative,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"general", "news", "deep"},
		Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}

	// 1. POST bodyTemplate precedence.
	postSpec := protocol.DeclarativeSpec{
		BaseURL: srv.URL,
		Operations: map[string]protocol.HTTPOperation{
			protocol.CapSearch: {
				Method: http.MethodPost,
				Path:   "/search",
				BodyTemplate: map[string]any{
					"query":        "{query}",
					"topic":        "{topic}",
					"search_depth": "{searchDepth}",
					"type":         "auto",
				},
				ModeOverrides: map[string]protocol.ModeOverride{
					"news": {BodyFields: map[string]any{"topic": "news", "type": "fresh"}},
					"deep": {BodyFields: map[string]any{"search_depth": "advanced"}},
				},
				Response: protocol.ResponseSpec{
					ItemsPath: []string{"results"},
					Fields:    protocol.FieldMapping{Title: []string{"title"}, URL: []string{"url"}, Snippet: []string{"snippet"}},
				},
			},
		},
	}
	postExec := pluginexec.NewDeclarative(manifest, postSpec, srv.Client())
	if _, err := postExec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "q", Mode: "news", Topic: "finance", MaxResults: 2, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("POST explicit override failed: %v", err)
	}
	if lastMethod != http.MethodPost || lastBody["topic"] != "finance" || lastBody["type"] != "fresh" {
		t.Fatalf("POST precedence broken: method=%s body=%+v", lastMethod, lastBody)
	}

	// 2. GET queryParams precedence (symmetric with POST).
	getSpec := protocol.DeclarativeSpec{
		BaseURL: srv.URL,
		Operations: map[string]protocol.HTTPOperation{
			protocol.CapSearch: {
				Method: http.MethodGet,
				Path:   "/search",
				QueryParams: []protocol.QueryParamSpec{
					{Name: "q", Value: "{query}"},
					{Name: "topic", Value: "{topic}", OmitEmpty: true},
					{Name: "fmt", Value: "brief"},
				},
				ModeOverrides: map[string]protocol.ModeOverride{
					"news": {
						QueryParams: []protocol.QueryParamSpec{
							{Name: "topic", Value: "news"},
							{Name: "fmt", Value: "news-full"},
						},
					},
				},
				Response: protocol.ResponseSpec{
					ItemsPath: []string{"results"},
					Fields:    protocol.FieldMapping{Title: []string{"title"}, URL: []string{"url"}, Snippet: []string{"snippet"}},
				},
			},
		},
	}
	getExec := pluginexec.NewDeclarative(manifest, getSpec, srv.Client())

	// Unset topic -> modeOverride fills topic=news and overrides static fmt=news-full.
	if _, err := getExec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "q", Mode: "news", MaxResults: 2, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("GET default modeOverride failed: %v", err)
	}
	if lastQuery["topic"] != "news" || lastQuery["fmt"] != "news-full" {
		t.Fatalf("GET default override broken: query=%+v", lastQuery)
	}

	// Explicit topic=finance -> explicit flag wins over modeOverride, static fmt still yields.
	if _, err := getExec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "q", Mode: "news", Topic: "finance", MaxResults: 2, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("GET explicit override failed: %v", err)
	}
	if lastQuery["topic"] != "finance" || lastQuery["fmt"] != "news-full" {
		t.Fatalf("GET explicit precedence broken: query=%+v", lastQuery)
	}
}

// TestContractOutputBudgetAllPaths ensures --max-output is honored with UTF-8 rune safety
// across ALL output paths: search (fused/chain/single), local-fetch extract, and external extract.
func TestContractOutputBudgetAllPaths(t *testing.T) {
	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "budget-data"), Source: datadir.SourceFlag, IsOverride: true}
	cd := cooldown.New(dir)
	longChinese := strings.Repeat("多字节中文输出预算测试文本", 40) // 520 runes

	prov := &captureProvider{
		manifest: protocol.Manifest{
			ProtocolVersion: protocol.VersionV1,
			ID:              "budget-prov",
			Name:            "Budget Prov",
			Version:         "1.0.0",
			Kind:            protocol.KindDeclarative,
			Capabilities:    []string{protocol.CapSearch, protocol.CapExtract},
			Modes:           []string{"general", "extract"},
			Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 10},
		},
		docText: longChinese,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(longChinese))
	}))
	defer srv.Close()

	localFn := func(ctx context.Context, targetURL string, timeout time.Duration, maxChars int, allowPrivate bool) (protocol.ExtractDocument, error) {
		return localfetch.Fetch(ctx, localfetch.Request{
			URL:                 targetURL,
			Timeout:             timeout,
			MaxChars:            maxChars,
			AllowPrivateNetwork: allowPrivate,
		})
	}
	runner := engine.NewRunner([]engine.Provider{prov}, cd, redact.New(), localFn)

	// Path 1: search truncation.
	searchResp := runner.Run(context.Background(), engine.RunRequest{
		Query:          "budget",
		Mode:           registry.ModeGeneral,
		MaxResults:     5,
		MaxOutputChars: 120,
		Deadline:       5 * time.Second,
		AttemptLimit:   3 * time.Second,
	})
	if searchResp.Status != engine.StatusOK || !searchResp.Truncated || len(searchResp.Results) != 1 {
		t.Fatalf("search output budget failed: status=%s trunc=%v results=%d", searchResp.Status, searchResp.Truncated, len(searchResp.Results))
	}

	// Path 2: local-fetch extract truncation.
	localResp := runner.Run(context.Background(), engine.RunRequest{
		URL:                 srv.URL,
		Mode:                registry.ModeExtract,
		MaxOutputChars:      80,
		AllowPrivateNetwork: true,
		Deadline:            5 * time.Second,
		AttemptLimit:        3 * time.Second,
	})
	if localResp.Status != engine.StatusOK || localResp.Document == nil || !localResp.Truncated || !localResp.Document.Truncated {
		t.Fatalf("local extract budget failed: %+v", localResp)
	}
	if len([]rune(localResp.Document.Content)) > 80 || !utf8.ValidString(localResp.Document.Content) {
		t.Fatalf("local extract rune/UTF-8 invariant broken: runes=%d valid=%v", len([]rune(localResp.Document.Content)), utf8.ValidString(localResp.Document.Content))
	}

	// Path 3: external plugin extract truncation.
	extResp := runner.Run(context.Background(), engine.RunRequest{
		URL:             "https://docs.example/long",
		Mode:            registry.ModeExtract,
		PinnedProviders: []string{"budget-prov"},
		MaxOutputChars:  80,
		Deadline:        5 * time.Second,
		AttemptLimit:    3 * time.Second,
	})
	if extResp.Status != engine.StatusOK || extResp.Document == nil || !extResp.Truncated || !extResp.Document.Truncated {
		t.Fatalf("external extract budget failed: %+v", extResp)
	}
	if len([]rune(extResp.Document.Content)) > 80 || !utf8.ValidString(extResp.Document.Content) {
		t.Fatalf("external extract rune/UTF-8 invariant broken: runes=%d valid=%v", len([]rune(extResp.Document.Content)), utf8.ValidString(extResp.Document.Content))
	}
}

// TestContractSingleJSONEnvelopeAllCommands runs a matrix of CLI commands across both success
// and error exit codes with --json and asserts stdout ALWAYS contains exactly ONE valid JSON
// object followed immediately by EOF (never concatenated double JSON or stray text).
func TestContractSingleJSONEnvelopeAllCommands(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "single-json-data")

	cases := []struct {
		name       string
		args       []string
		expectExit int
	}{
		{"version-ok", []string{"--json", "version"}, exitcode.OK},
		{"version-bad-flag", []string{"--json", "version", "--nope"}, exitcode.InvalidArgument},
		{"modes-ok", []string{"--data-dir", dataDir, "--json", "modes"}, exitcode.OK},
		{"guide-list-ok", []string{"--json", "guide"}, exitcode.OK},
		{"guide-missing", []string{"--json", "guide", "no-such-topic"}, exitcode.NotFound},
		{"config-show-ok", []string{"--data-dir", dataDir, "--json", "config", "show"}, exitcode.OK},
		{"config-bad-bool", []string{"--data-dir", dataDir, "--json", "config", "set", "--dry-run=nope"}, exitcode.InvalidArgument},
		{"plugin-list-ok", []string{"--data-dir", dataDir, "--json", "plugin", "list"}, exitcode.OK},
		{"plugin-info-missing", []string{"--data-dir", dataDir, "--json", "plugin", "info", "missing"}, exitcode.NotFound},
		{"cooldown-list-ok", []string{"--data-dir", dataDir, "--json", "cooldown", "list"}, exitcode.OK},
		{"doctor-ok", []string{"--data-dir", dataDir, "--json", "doctor"}, exitcode.OK},
		{"search-missing-query", []string{"--data-dir", dataDir, "--json", "search"}, exitcode.InvalidArgument},
		{"search-unavailable", []string{"--data-dir", dataDir, "--json", "search", "hello"}, exitcode.SourceFailed},
		{"search-unknown-provider", []string{"--data-dir", dataDir, "--json", "search", "hello", "-p", "nope"}, exitcode.SourceFailed},
		{"extract-missing-url", []string{"--data-dir", dataDir, "--json", "extract"}, exitcode.InvalidArgument},
		{"extract-private-blocked", []string{"--data-dir", dataDir, "--json", "extract", "http://127.0.0.1:9/"}, exitcode.SourceFailed},
		{"unknown-subcommand", []string{"--json", "no-such-cmd"}, exitcode.InvalidArgument},
	}

	for _, tc := range cases {
		code, out, _ := runCLI(tc.args, "")
		if code != tc.expectExit {
			t.Fatalf("[%s] exit=%d want=%d raw=%q", tc.name, code, tc.expectExit, out)
		}
		dec := json.NewDecoder(strings.NewReader(out))
		var env jsonEnvelope
		if err := dec.Decode(&env); err != nil {
			t.Fatalf("[%s] stdout is not valid JSON: err=%v raw=%q", tc.name, err, out)
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			t.Fatalf("[%s] stdout contains trailing or second JSON value (double-envelope bug!): err=%v extra=%+v raw=%q", tc.name, err, extra, out)
		}
		if (code == exitcode.OK) != env.OK {
			t.Fatalf("[%s] exit code %d mismatches ok=%v", tc.name, code, env.OK)
		}
		if !env.OK && (env.Error == nil || env.Error.Code == "") {
			t.Fatalf("[%s] error envelope missing error.code: %+v", tc.name, env)
		}
	}
}
