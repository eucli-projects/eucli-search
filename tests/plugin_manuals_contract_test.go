package tests

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eucli-search/internal/exitcode"
)

func writeZipFile(t *testing.T, dest string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestContractUniformPluginHelpGuideAndScopedOptions(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "manuals-data")

	var seenA, seenB map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/a":
			seenA = body
		case "/b":
			seenB = body
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Hit","url":"https://example.com/` + strings.TrimPrefix(r.URL.Path, "/") + `","snippet":"ok"}]}`))
	}))
	defer srv.Close()

	// Plugin A: rich v1.1 manifest with structured options + guide.md.
	zipA := filepath.Join(t.TempDir(), "alpha.zip")
	writeZipFile(t, zipA, map[string]string{
		"manifest.json": `{
			"protocolVersion": 1,
			"id": "alpha",
			"name": "Alpha Search",
			"description": "Alpha test engine",
			"version": "1.1.0",
			"kind": "declarative",
			"capabilities": ["search"],
			"modes": ["general"],
			"auth": {"required": false, "allowAnonymous": true},
			"limits": {"defaultMaxResults": 5, "maxResults": 20},
			"guide": "guide.md",
			"options": [
				{"name": "tone", "type": "enum", "enum": ["neutral", "strict"], "default": "neutral", "description": "排序严格度"},
				{"name": "limit_blocks", "type": "int", "description": "最大片段数"}
			]
		}`,
		"spec.json": `{
			"baseUrl": "` + srv.URL + `",
			"operations": {
				"search": {
					"method": "POST",
					"path": "/a",
					"bodyTemplate": {
						"query": "{query}",
						"count": "$maxResults",
						"tone": "{option.tone}",
						"limit_blocks": "$option:limit_blocks"
					},
					"response": {
						"itemsPath": ["results"],
						"fields": {"title": ["title"], "url": ["url"], "snippet": ["snippet"]}
					}
				}
			}
		}`,
		"guide.md": "# Alpha Search 实战指南\n\n## 一、定位与适用场景\n适合测试。\n",
	})

	// Plugin B: legacy v1.0 manifest without options or guide.md (must remain 100% compatible!).
	zipB := filepath.Join(t.TempDir(), "beta.zip")
	writeZipFile(t, zipB, map[string]string{
		"manifest.json": `{
			"protocolVersion": 1,
			"id": "beta",
			"name": "Beta Search",
			"description": "Legacy engine without guide",
			"version": "1.0.0",
			"kind": "declarative",
			"capabilities": ["search"],
			"modes": ["general"],
			"auth": {"required": false, "allowAnonymous": true},
			"limits": {"defaultMaxResults": 5, "maxResults": 20}
		}`,
		"spec.json": `{
			"baseUrl": "` + srv.URL + `",
			"operations": {
				"search": {
					"method": "POST",
					"path": "/b",
					"bodyTemplate": {
						"query": "{query}",
						"count": "$maxResults",
						"tone": "{option.tone}"
					},
					"response": {
						"itemsPath": ["results"],
						"fields": {"title": ["title"], "url": ["url"], "snippet": ["snippet"]}
					}
				}
			}
		}`,
	})

	for _, z := range []string{zipA, zipB} {
		if code, out, errOut := runCLI([]string{"--data-dir", dataDir, "--json", "plugin", "import", z}, ""); code != exitcode.OK {
			t.Fatalf("import %s failed: code=%d out=%s err=%s", z, code, out, errOut)
		}
	}

	// 1. Uniform `plugin help <id>` works identically for rich AND legacy plugins (JSON + text).
	code, outA, _ := runCLI([]string{"--data-dir", dataDir, "--json", "plugin", "help", "alpha"}, "")
	if code != exitcode.OK {
		t.Fatalf("plugin help alpha failed: code=%d out=%s", code, outA)
	}
	var helpA struct {
		OK   bool `json:"ok"`
		Data struct {
			ID            string   `json:"id"`
			StandardFlags []string `json:"standardFlags"`
			HasGuide      bool     `json:"hasGuide"`
			GuideTopic    string   `json:"guideTopic"`
			Options       []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(outA), &helpA); err != nil || !helpA.OK {
		t.Fatalf("decode plugin help alpha failed: %v %s", err, outA)
	}
	if helpA.Data.ID != "alpha" || !helpA.Data.HasGuide || helpA.Data.GuideTopic != "plugin:alpha" || len(helpA.Data.Options) != 2 {
		t.Fatalf("unexpected plugin help alpha payload: %+v", helpA.Data)
	}

	code, outB, _ := runCLI([]string{"--data-dir", dataDir, "--json", "plugin", "help", "beta"}, "")
	if code != exitcode.OK || !strings.Contains(outB, `"hasGuide": false`) {
		t.Fatalf("legacy plugin help beta failed: code=%d out=%s", code, outB)
	}

	// 2. Host `guide` preserves all built-in host topics AND lists installed `plugin:alpha`.
	code, guideList, _ := runCLI([]string{"--data-dir", dataDir, "--json", "guide"}, "")
	if code != exitcode.OK {
		t.Fatalf("guide list failed: code=%d out=%s", code, guideList)
	}
	if !strings.Contains(guideList, `"overview"`) || !strings.Contains(guideList, `"plugin:alpha"`) {
		t.Fatalf("guide list must retain host topics and include plugin:alpha, got:\n%s", guideList)
	}

	// 3. `guide plugin:alpha` and `plugin guide alpha` return identical content & shape.
	code1, g1, _ := runCLI([]string{"--data-dir", dataDir, "--json", "guide", "plugin:alpha"}, "")
	code2, g2, _ := runCLI([]string{"--data-dir", dataDir, "--json", "plugin", "guide", "alpha"}, "")
	if code1 != exitcode.OK || code2 != exitcode.OK || g1 != g2 || !strings.Contains(g1, "Alpha Search 实战指南") {
		t.Fatalf("guide plugin:alpha and plugin guide alpha mismatch: c1=%d c2=%d\ng1=%s\ng2=%s", code1, code2, g1, g2)
	}

	// Legacy plugin without guide returns NotFound (exit 5).
	if code, _, _ := runCLI([]string{"--data-dir", dataDir, "--json", "guide", "plugin:beta"}, ""); code != exitcode.NotFound {
		t.Fatalf("expected exit %d for legacy plugin without guide, got %d", exitcode.NotFound, code)
	}

	// 4. Scoped --option routes cleanly in multi-provider fused run without leaking across providers.
	code, fusedOut, _ := runCLI([]string{
		"--data-dir", dataDir, "--json", "search", "hello",
		"--strategy", "fused", "--sources", "2",
		"--option", "alpha.tone=strict",
		"--option", "alpha.limit_blocks=3",
	}, "")
	if code != exitcode.OK {
		t.Fatalf("fused search with scoped options failed: code=%d out=%s", code, fusedOut)
	}
	if seenA["tone"] != "strict" || seenA["limit_blocks"] != float64(3) {
		t.Fatalf("alpha did not receive coerced scoped options: %+v", seenA)
	}
	if _, leaked := seenB["tone"]; leaked {
		t.Fatalf("alpha scoped option leaked to beta: %+v", seenB)
	}

	// 5. Invalid scoped option value fails fast with exit 2 before calling upstream.
	if code, _, _ := runCLI([]string{
		"--data-dir", dataDir, "--json", "search", "hello",
		"--option", "alpha.tone=not-in-enum",
	}, ""); code != exitcode.InvalidArgument {
		t.Fatalf("expected exit %d on invalid scoped enum option, got %d", exitcode.InvalidArgument, code)
	}
}
