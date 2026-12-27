package pluginexec

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"eucli-search/internal/protocol"
)

func TestHelperExecutablePluginProcess(t *testing.T) {
	mode := os.Getenv("ESEARCH_TEST_PLUGIN_MODE")
	if mode == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var msg protocol.WireMessage
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			os.Exit(2)
		}
		switch msg.Type {
		case "hello":
			ver := protocol.VersionV1
			if mode == "bad-version" {
				ver = 99
			}
			_ = enc.Encode(protocol.WireMessage{
				ProtocolVersion: ver,
				Type:            "ready",
				PluginID:        msg.PluginID,
				Version:         "1.0.0",
				Capabilities:    []string{protocol.CapSearch},
			})
		case "search":
			if mode == "rate-limit" {
				ok := false
				_ = enc.Encode(protocol.WireMessage{
					ProtocolVersion: protocol.VersionV1,
					Type:            "result",
					RequestID:       msg.RequestID,
					OK:              &ok,
					Error: &protocol.ProviderError{
						Category: protocol.ErrCatRateLimit,
						Code:     "RATE_LIMIT",
						Message:  "too many requests",
					},
				})
				continue
			}
			ok := true
			_ = enc.Encode(protocol.WireMessage{
				ProtocolVersion: protocol.VersionV1,
				Type:            "result",
				RequestID:       msg.RequestID,
				OK:              &ok,
				Result: &protocol.ExecuteResult{
					Items: []protocol.SearchItem{
						{
							Title:   "Exec Hit for " + msg.Payload.Query,
							URL:     "https://zhihu.example/question/1",
							Snippet: "KeyLen=" + string(rune('0'+len(msg.Payload.APIKey))),
							Author:  "tester",
						},
					},
				},
			})
		case "health":
			ok := true
			_ = enc.Encode(protocol.WireMessage{
				ProtocolVersion: protocol.VersionV1,
				Type:            "result",
				RequestID:       msg.RequestID,
				OK:              &ok,
				Result:          &protocol.ExecuteResult{Metadata: map[string]any{"healthy": true}},
			})
		case "stop":
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestDeclarativeExecutorSearchModeOverrideAndErrorClassification(t *testing.T) {
	var seenAuth, seenPath string
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenPath = r.URL.Path
		if seenAuth == "Bearer expired-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid token"}`))
			return
		}
		if seenAuth == "Bearer throttled-key" {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"rate limited"}`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"code": 0,
			"answer": "Go 1.27 is fast.",
			"cost_usd": 0.002,
			"data": {
				"results": [
					{"title": "Go Release", "url": "https://go.dev/doc", "snippet": "Release notes", "score": 0.95}
				]
			}
		}`))
	}))
	defer srv.Close()

	zero := 0
	manifest := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              "mock-decl",
		Name:            "Mock Decl",
		Version:         "1.0.0",
		Kind:            protocol.KindDeclarative,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"general", "news"},
		Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
	spec := protocol.DeclarativeSpec{
		BaseURL: srv.URL,
		Operations: map[string]protocol.HTTPOperation{
			protocol.CapSearch: {
				Method:     http.MethodPost,
				Path:       "/v1/search",
				AuthHeader: &protocol.AuthHeaderSpec{Name: "Authorization", Prefix: "Bearer "},
				BodyTemplate: map[string]any{
					"query":       "{query}",
					"max_results": "$maxResults",
					"zone":        "{zone}",
				},
				ModeOverrides: map[string]protocol.ModeOverride{
					"news": {
						Path:       "/v1/news",
						BodyFields: map[string]any{"topic": "news"},
					},
				},
				Response: protocol.ResponseSpec{
					CodeField:    "code",
					ExpectedCode: &zero,
					ItemsPath:    []string{"data.results"},
					AnswerPath:   []string{"answer"},
					CostPath:     []string{"cost_usd"},
					Fields: protocol.FieldMapping{
						Title:   []string{"title"},
						URL:     []string{"url"},
						Snippet: []string{"snippet"},
						Score:   []string{"score"},
					},
				},
			},
		},
	}

	exec := NewDeclarative(manifest, spec, srv.Client())

	// Success with news mode override + empty optional zone omitted.
	res, err := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation:  protocol.CapSearch,
		Query:      "Go 1.27",
		Mode:       "news",
		MaxResults: 7,
		TimeoutMs:  5000,
		APIKey:     "good-key",
	})
	if err != nil {
		t.Fatalf("declarative Execute failed: %v", err)
	}
	if seenPath != "/v1/news" || seenAuth != "Bearer good-key" {
		t.Fatalf("unexpected path/auth: path=%q auth=%q", seenPath, seenAuth)
	}
	if _, hasEmptyZone := seenBody["zone"]; hasEmptyZone {
		t.Fatalf("empty optional template field zone must be omitted, got body=%+v", seenBody)
	}
	if seenBody["topic"] != "news" || int(seenBody["max_results"].(float64)) != 7 {
		t.Fatalf("modeOverride or typed $maxResults failed: %+v", seenBody)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "Go Release" || res.Answer != "Go 1.27 is fast." {
		t.Fatalf("unexpected parsed result: %+v", res)
	}
	if res.CostUSD == nil || *res.CostUSD != 0.002 {
		t.Fatalf("expected costUsd=0.002, got %+v", res.CostUSD)
	}

	// Auth failure maps to ErrCatAuth.
	_, err = exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "x", MaxResults: 3, TimeoutMs: 5000, APIKey: "expired-key",
	})
	provErr := AsProviderError(err)
	if provErr == nil || provErr.Category != protocol.ErrCatAuth {
		t.Fatalf("expected auth ProviderError, got %v", err)
	}

	// 429 maps to ErrCatRateLimit with RetryAfter parsed.
	_, err = exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "x", MaxResults: 3, TimeoutMs: 5000, APIKey: "throttled-key",
	})
	provErr = AsProviderError(err)
	if provErr == nil || provErr.Category != protocol.ErrCatRateLimit || provErr.RetryAfter != 60 {
		t.Fatalf("expected rate_limit with RetryAfter=60, got %+v", provErr)
	}
}

func TestExecutableExecutorHandshakeSearchAndProtocolRejection(t *testing.T) {
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pluginDir := t.TempDir()
	binSub := filepath.Join(pluginDir, "bin")
	if err := os.MkdirAll(binSub, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "mock-exec"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	rawBin, err := os.ReadFile(testBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binSub, binName), rawBin, 0o755); err != nil {
		t.Fatal(err)
	}

	manifest := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              "mock-exec",
		Name:            "Mock Exec",
		Version:         "1.0.0",
		Kind:            protocol.KindExecutable,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"community"},
		Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 10},
		Binaries:        []protocol.BinaryTarget{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Path: "bin/" + binName}},
		StopTimeoutMs:   2000,
	}

	exec := NewExecutable(manifest, pluginDir, t.TempDir(), "0.1.0")
	exec.ExtraArgs = []string{"-test.run=^TestHelperExecutablePluginProcess$"}
	exec.ExtraEnv = []string{"ESEARCH_TEST_PLUGIN_MODE=ok"}

	// Probe handshake succeeds.
	if err := exec.Probe(context.Background(), 5*time.Second); err != nil {
		t.Fatalf("executable Probe failed: %v", err)
	}

	// Execute search via stdio JSON.
	res, err := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation:  protocol.CapSearch,
		Query:      "Go plugins",
		MaxResults: 5,
		TimeoutMs:  5000,
		APIKey:     "12345",
	})
	if err != nil {
		t.Fatalf("executable Execute failed: %v", err)
	}
	if len(res.Items) != 1 || !strings.Contains(res.Items[0].Title, "Go plugins") || res.Items[0].Snippet != "KeyLen=5" {
		t.Fatalf("unexpected executable result: %+v", res)
	}

	// Rate limit error propagated cleanly.
	exec.ExtraEnv = []string{"ESEARCH_TEST_PLUGIN_MODE=rate-limit"}
	_, err = exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "q", MaxResults: 3, TimeoutMs: 5000,
	})
	provErr := AsProviderError(err)
	if provErr == nil || provErr.Category != protocol.ErrCatRateLimit {
		t.Fatalf("expected ErrCatRateLimit, got %v", err)
	}

	// Protocol version mismatch MUST fail fast during probe.
	exec.ExtraEnv = []string{"ESEARCH_TEST_PLUGIN_MODE=bad-version"}
	if err := exec.Probe(context.Background(), 5*time.Second); err == nil {
		t.Fatal("protocol version mismatch must fail probe")
	}
}

func TestDeclarativeExplicitFlagOverridesModeOverrideWhileStaticDefaultYields(t *testing.T) {
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBody = nil
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"ok","url":"https://example.com","snippet":"s"}]}`))
	}))
	defer srv.Close()

	manifest := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              "mock-override",
		Name:            "Mock Override",
		Version:         "1.0.0",
		Kind:            protocol.KindDeclarative,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"general", "news", "deep"},
		Limits:          protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
	spec := protocol.DeclarativeSpec{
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
					"news": {
						BodyFields: map[string]any{
							"topic": "news",
							"type":  "fresh",
						},
					},
					"deep": {
						BodyFields: map[string]any{
							"search_depth": "advanced",
						},
					},
				},
				Response: protocol.ResponseSpec{
					ItemsPath: []string{"results"},
					Fields: protocol.FieldMapping{
						Title:   []string{"title"},
						URL:     []string{"url"},
						Snippet: []string{"snippet"},
					},
				},
			},
		},
	}

	exec := NewDeclarative(manifest, spec, srv.Client())

	// Case 1: no explicit --topic -> modeOverride sets topic=news AND overrides static default type=fresh.
	if _, err := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "earnings", Mode: "news", MaxResults: 3, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("case 1 failed: %v", err)
	}
	if seenBody["topic"] != "news" || seenBody["type"] != "fresh" {
		t.Fatalf("expected modeOverride defaults topic=news & type=fresh, got %+v", seenBody)
	}

	// Case 2: explicit --topic finance in news mode -> explicit CLI flag MUST win over modeOverride, while static default type still yields.
	if _, err := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "earnings", Mode: "news", Topic: "finance", MaxResults: 3, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("case 2 failed: %v", err)
	}
	if seenBody["topic"] != "finance" || seenBody["type"] != "fresh" {
		t.Fatalf("explicit topic=finance must override modeOverride while static type yields, got %+v", seenBody)
	}

	// Case 3: explicit --search-depth basic in deep mode -> explicit CLI flag MUST win.
	if _, err := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation: protocol.CapSearch, Query: "deep topic", Mode: "deep", SearchDepth: "basic", MaxResults: 3, TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("case 3 failed: %v", err)
	}
	if seenBody["search_depth"] != "basic" {
		t.Fatalf("explicit search_depth=basic must override modeOverride advanced, got %+v", seenBody)
	}
}
