package tests

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"eucli-search/internal/protocol"
)

func buildTestPluginZip(t *testing.T, id, version, endpoint string) ([]byte, string) {
	t.Helper()
	m := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              id,
		Name:            "Mock " + id,
		Description:     "E2E mock search provider",
		Version:         version,
		Kind:            protocol.KindDeclarative,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"general", "news"},
		CLICompatibility: protocol.Compatibility{
			MinimumVersion:          "0.1.0",
			MaximumVersionExclusive: "1.0.0",
		},
		Auth:   protocol.AuthSpec{Required: true, AllowAnonymous: false},
		Limits: protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
	s := protocol.DeclarativeSpec{
		BaseURL: endpoint,
		Operations: map[string]protocol.HTTPOperation{
			protocol.CapSearch: {
				Method:     http.MethodPost,
				Path:       "/search",
				AuthHeader: &protocol.AuthHeaderSpec{Name: "Authorization", Prefix: "Bearer "},
				BodyTemplate: map[string]any{
					"query":       "{query}",
					"max_results": "$maxResults",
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
	mb, _ := json.MarshalIndent(m, "", "  ")
	sb, _ := json.MarshalIndent(s, "", "  ")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string][]byte{"manifest.json": mb, "spec.json": sb} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestE2EPluginInstallConfigureSearchDoctorAndExtractLifecycle(t *testing.T) {
	binPath := buildBinaryForE2E(t)
	dataDir := filepath.Join(t.TempDir(), "esearch-data")
	emptyCWD := t.TempDir()

	tokA := "demo-" + "alpha-1111"
	tokB := "demo-" + "beta-2222"

	// Mock upstream search server + static page server.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a/search":
			if r.Header.Get("Authorization") != "Bearer "+tokA {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"title":"Consensus Doc","url":"https://docs.example/go","snippet":"From A"},{"title":"Only A","url":"https://a.example/1","snippet":"A"}]}`))
		case "/b/search":
			if r.Header.Get("Authorization") != "Bearer "+tokB {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"title":"Only B","url":"https://b.example/1","snippet":"B"},{"title":"Consensus Doc","url":"https://docs.example/go/","snippet":"From B"}]}`))
		case "/article":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Local Article</title></head><body><main><p>Extracted cleanly.</p></main></body></html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	// Build local offline registry directory mimicking eucli-search-plugins release catalog.
	regDir := t.TempDir()
	zipA, sumA := buildTestPluginZip(t, "prov-a", "1.0.0", upstream.URL+"/a")
	zipB, sumB := buildTestPluginZip(t, "prov-b", "1.0.0", upstream.URL+"/b")
	if err := os.WriteFile(filepath.Join(regDir, "prov-a.zip"), zipA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(regDir, "prov-b.zip"), zipB, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := protocol.RegistryIndex{
		SchemaVersion: 1,
		UpdatedAt:     "2026-12-27T10:00:00Z",
		Plugins: []protocol.RegistryEntry{
			{
				ID: "prov-a", Name: "Prov A", Description: "A", Kind: protocol.KindDeclarative,
				Capabilities: []string{protocol.CapSearch}, Modes: []string{"general", "news"}, LatestVersion: "1.0.0",
				Versions: []protocol.RegistryVersion{{
					Version: "1.0.0", ProtocolVersion: protocol.VersionV1, PublishedAt: "2026-12-27T10:00:00Z",
					Artifacts: []protocol.RegistryArtifact{{OS: "any", Arch: "any", URL: "prov-a.zip", SHA256: sumA, Size: int64(len(zipA)), Format: "zip"}},
				}},
			},
			{
				ID: "prov-b", Name: "Prov B", Description: "B", Kind: protocol.KindDeclarative,
				Capabilities: []string{protocol.CapSearch}, Modes: []string{"general", "news"}, LatestVersion: "1.0.0",
				Versions: []protocol.RegistryVersion{{
					Version: "1.0.0", ProtocolVersion: protocol.VersionV1, PublishedAt: "2026-12-27T10:00:00Z",
					Artifacts: []protocol.RegistryArtifact{{OS: "any", Arch: "any", URL: "prov-b.zip", SHA256: sumB, Size: int64(len(zipB)), Format: "zip"}},
				}},
			},
		},
	}
	idxBytes, _ := json.MarshalIndent(idx, "", "  ")
	idxPath := filepath.Join(regDir, "index.json")
	if err := os.WriteFile(idxPath, idxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	runBin := func(stdin string, args ...string) string {
		t.Helper()
		full := append([]string{"--data-dir", dataDir, "--json"}, args...)
		cmd := exec.Command(binPath, full...)
		cmd.Dir = emptyCWD
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("esearch %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	// 1. Point registry source to local catalog and install both plugins.
	runBin("", "config", "set", "--registry-source", idxPath)
	catOut := runBin("", "plugin", "catalog")
	if !strings.Contains(catOut, `"prov-a"`) || !strings.Contains(catOut, `"prov-b"`) {
		t.Fatalf("catalog missing plugins: %s", catOut)
	}
	runBin("", "plugin", "install", "prov-a")
	runBin("", "plugin", "install", "prov-b")

	// 2. Configure API keys via stdin and verify config show masks secrets.
	runBin(tokA, "config", "provider-set", "prov-a", "--api-key-file", "-")
	runBin(tokB, "config", "provider-set", "prov-b", "--api-key-file", "-")
	showOut := runBin("", "config", "show")
	if strings.Contains(showOut, tokA) || strings.Contains(showOut, tokB) {
		t.Fatalf("config show leaked plaintext API key: %s", showOut)
	}

	// 3. Fused search ranks Consensus Doc #1 with both sources.
	searchOut := runBin("", "search", "golang docs", "--strategy", "fused", "--sources", "2")
	var parsedSearch struct {
		OK   bool `json:"ok"`
		Data struct {
			Status  string `json:"status"`
			Results []struct {
				Title   string   `json:"title"`
				Sources []string `json:"sources"`
			} `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(searchOut), &parsedSearch); err != nil {
		t.Fatalf("decode search JSON failed: %v\n%s", err, searchOut)
	}
	if !parsedSearch.OK || parsedSearch.Data.Status != "ok" || len(parsedSearch.Data.Results) != 3 {
		t.Fatalf("unexpected fused search output: %s", searchOut)
	}
	if parsedSearch.Data.Results[0].Title != "Consensus Doc" || len(parsedSearch.Data.Results[0].Sources) != 2 {
		t.Fatalf("expected Consensus Doc ranked first with 2 sources: %+v", parsedSearch.Data.Results)
	}

	// 4. Built-in local-fetch extract works with --allow-private-network.
	extOut := runBin("", "extract", upstream.URL+"/article", "--allow-private-network")
	if !strings.Contains(extOut, "Extracted cleanly.") {
		t.Fatalf("extract output missing page body: %s", extOut)
	}

	// 5. Doctor, modes, cooldown, and plugin removal all succeed cleanly.
	docOut := runBin("", "doctor")
	if !strings.Contains(docOut, `"probeOk": true`) {
		t.Fatalf("doctor probe failed: %s", docOut)
	}
	modesOut := runBin("", "modes")
	if !strings.Contains(modesOut, "prov-a") || !strings.Contains(modesOut, "local-fetch(builtin)") {
		t.Fatalf("modes matrix missing expected entries: %s", modesOut)
	}
	runBin("", "cooldown", "list")
	runBin("", "plugin", "remove", "prov-b")
}
