package tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-search/internal/cli"
	"eucli-search/internal/exitcode"
)

func TestContract_CustomDispatchStrategyLifecycleAndGuide(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "esearch-data")

	// 1. Offline guide must expose the dedicated `dispatch` chapter.
	code, out, errOut := runDispatchCLI([]string{"guide"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "dispatch") {
		t.Fatalf("expected guide catalog to list dispatch topic, code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runDispatchCLI([]string{"guide", "dispatch"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "round-robin") || !strings.Contains(out, "race") || !strings.Contains(out, "strategy") {
		t.Fatalf("expected rich dispatch guide content, code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. Old v0.2.0 config.json without strategies/modeStrategies must load cleanly (backward compatibility).
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyCfg := `{"version":2,"logLevel":"info","note":"legacy","defaultMode":"auto","defaultSources":3,"defaultMaxResults":8,"defaultMaxOutputChars":20000,"providers":{"alpha":{"enabled":true,"apiKeys":["tok-legacy"]}}}`
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), []byte(legacyCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runDispatchCLI([]string{"--json", "config", "show"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "legacy") {
		t.Fatalf("legacy config failed to load cleanly: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. Create named strategy presets via CLI with CAS and dry-run.
	code, _, errOut = runDispatchCLI([]string{"strategy", "set", "cost-first", "--algorithm", "chain", "--providers", "beta,alpha", "--desc", "优先省钱", "--expected-version", "2", "--dry-run"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("dry-run strategy set failed: code=%d err=%q", code, errOut)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "set", "cost-first", "--algorithm", "chain", "--providers", "beta,alpha", "--desc", "优先省钱", "--expected-version", "2"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy set failed: code=%d err=%q", code, errOut)
	}
	// Wrong CAS version must exit 6 (VERSION_CONFLICT).
	code, _, _ = runDispatchCLI([]string{"strategy", "set", "fast-race", "--algorithm", "race", "--sources", "2", "--expected-version", "2"}, dataDir)
	if code != exitcode.Conflict {
		t.Fatalf("expected exit code %d on version conflict, got %d", exitcode.Conflict, code)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "set", "rr-pool", "--algorithm", "round-robin", "--providers", "alpha,beta", "--strict"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy set rr-pool failed: code=%d err=%q", code, errOut)
	}

	// 4. Bind mode & set global default strategy.
	code, _, errOut = runDispatchCLI([]string{"strategy", "default", "cost-first"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy default failed: code=%d err=%q", code, errOut)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "bind", "news", "rr-pool"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy bind failed: code=%d err=%q", code, errOut)
	}

	// 5. Inspect via list & show (JSON + text).
	code, out, errOut = runDispatchCLI([]string{"--json", "strategy", "list"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "cost-first") || !strings.Contains(out, "rr-pool") {
		t.Fatalf("strategy list failed: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runDispatchCLI([]string{"strategy", "show", "cost-first"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "beta") || !strings.Contains(out, "chain") {
		t.Fatalf("strategy show failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 6. Removing an in-use strategy must fail fast unless --force is passed.
	code, _, _ = runDispatchCLI([]string{"strategy", "remove", "cost-first"}, dataDir)
	if code == exitcode.OK {
		t.Fatalf("expected removing active default strategy without --force to fail")
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "remove", "cost-first", "--force"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("expected --force remove to succeed: code=%d err=%q", code, errOut)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "unbind", "news"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy unbind failed: code=%d err=%q", code, errOut)
	}
}

func TestE2E_CustomNamedStrategyAndRoundRobinExecution(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "esearch-e2e-dispatch")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prov := strings.TrimPrefix(r.URL.Path, "/")
		prov = strings.TrimSuffix(prov, "/search")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"title": "hit-from-" + prov, "url": "https://" + prov + ".example/doc", "snippet": "snippet-" + prov},
			},
		})
	}))
	defer srv.Close()

	// Install two minimal declarative plugins (alpha, beta) pointing to mock server.
	for _, id := range []string{"alpha", "beta"} {
		zipBytes, _ := buildTestPluginZip(t, id, "1.0.0", srv.URL+"/"+id)
		zipPath := filepath.Join(t.TempDir(), id+".zip")
		if err := os.WriteFile(zipPath, zipBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := runDispatchCLI([]string{"plugin", "import", zipPath}, dataDir)
		if code != exitcode.OK {
			t.Fatalf("import %s failed: code=%d err=%q", id, code, errOut)
		}
		code, _, errOut = runDispatchCLI([]string{"config", "provider-set", id, "--api-key", "tok-" + id}, dataDir)
		if code != exitcode.OK {
			t.Fatalf("provider-set %s failed: code=%d err=%q", id, code, errOut)
		}
	}

	// Create beta-first chain strategy and set as default.
	code, _, errOut := runDispatchCLI([]string{"strategy", "set", "beta-first", "--algorithm", "chain", "--providers", "beta,alpha"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy set beta-first failed: %s", errOut)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "default", "beta-first"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy default failed: %s", errOut)
	}

	// Zero-flag search MUST automatically use default strategy beta-first -> beta wins!
	code, out, errOut := runDispatchCLI([]string{"--json", "search", "--no-top-up", "hello"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("search with default preset failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Routing struct {
				Strategy       string `json:"strategy"`
				StrategyPreset string `json:"strategyPreset"`
			} `json:"routing"`
			Results []struct {
				Title string `json:"title"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode json: %v\nraw=%s", err, out)
	}
	if env.Data.Routing.StrategyPreset != "beta-first" || env.Data.Routing.Strategy != "chain" || len(env.Data.Results) == 0 || env.Data.Results[0].Title != "hit-from-beta" {
		t.Fatalf("unexpected beta-first result: %+v", env.Data)
	}

	// Round-robin preset MUST alternate alpha -> beta -> alpha across invocations!
	code, _, errOut = runDispatchCLI([]string{"strategy", "set", "even-rr", "--algorithm", "round-robin", "--providers", "alpha,beta"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("strategy set even-rr failed: %s", errOut)
	}
	wantTitles := []string{"hit-from-alpha", "hit-from-beta", "hit-from-alpha"}
	for i, want := range wantTitles {
		code, out, errOut = runDispatchCLI([]string{"--json", "search", "--strategy", "even-rr", "--no-top-up", "rr"}, dataDir)
		if code != exitcode.OK {
			t.Fatalf("rr call %d failed: %s", i, errOut)
		}
		if !strings.Contains(out, want) {
			t.Fatalf("rr call %d: expected %q in output, got %s", i, want, out)
		}
	}

	// Cursor state is observable and resettable.
	code, out, errOut = runDispatchCLI([]string{"--json", "strategy", "cursors"}, dataDir)
	if code != exitcode.OK || !strings.Contains(out, "preset:even-rr") {
		t.Fatalf("expected preset:even-rr cursor listed, code=%d out=%s err=%s", code, out, errOut)
	}
	code, _, errOut = runDispatchCLI([]string{"strategy", "cursors", "--reset"}, dataDir)
	if code != exitcode.OK {
		t.Fatalf("cursors reset failed: %s", errOut)
	}
}

func runDispatchCLI(args []string, dataDir string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	fullArgs := append([]string{"--data-dir", dataDir}, args...)
	code := cli.Run(fullArgs, strings.NewReader(""), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}
