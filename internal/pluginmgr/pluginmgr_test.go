package pluginmgr

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"eucli-search/internal/datadir"
	"eucli-search/internal/protocol"
)

func buildZipBytes(t *testing.T, files map[string]string) ([]byte, string) {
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
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func makeDeclarativePluginFiles(id, version, baseURL string) map[string]string {
	m := protocol.Manifest{
		ProtocolVersion: protocol.VersionV1,
		ID:              id,
		Name:            "Plugin " + id,
		Description:     "Test declarative plugin",
		Version:         version,
		Kind:            protocol.KindDeclarative,
		Capabilities:    []string{protocol.CapSearch},
		Modes:           []string{"general"},
		CLICompatibility: protocol.Compatibility{
			MinimumVersion:          "0.1.0",
			MaximumVersionExclusive: "1.0.0",
		},
		Limits: protocol.LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
	s := protocol.DeclarativeSpec{
		BaseURL: baseURL,
		Operations: map[string]protocol.HTTPOperation{
			protocol.CapSearch: {
				Method: http.MethodPost,
				Path:   "/search",
				Response: protocol.ResponseSpec{
					ItemsPath: []string{"results"},
					Fields:    protocol.FieldMapping{Title: []string{"title"}, URL: []string{"url"}},
				},
			},
		},
	}
	mb, _ := json.MarshalIndent(m, "", "  ")
	sb, _ := json.MarshalIndent(s, "", "  ")
	return map[string]string{
		"manifest.json": string(mb),
		"spec.json":     string(sb),
	}
}

func TestInstallVerifyUpdateAndRollbackOnCorruptUpgrade(t *testing.T) {
	v1Zip, v1Sum := buildZipBytes(t, makeDeclarativePluginFiles("tavily", "1.0.0", "https://api.tavily.com"))
	// v2 has broken spec.json (missing itemsPath) so staging verification MUST reject it and keep v1 intact!
	brokenV2Files := makeDeclarativePluginFiles("tavily", "2.0.0", "https://api.tavily.com")
	brokenV2Files["spec.json"] = `{"baseUrl":"https://api.tavily.com","operations":{"search":{"method":"POST","path":"/search","response":{}}}}`
	v2BadZip, v2BadSum := buildZipBytes(t, brokenV2Files)
	v2GoodZip, v2GoodSum := buildZipBytes(t, makeDeclarativePluginFiles("tavily", "2.0.0", "https://api.tavily.com"))

	useBadV2 := true
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry/index.json":
			v2Bytes, v2Hash := v2GoodZip, v2GoodSum
			if useBadV2 {
				v2Bytes, v2Hash = v2BadZip, v2BadSum
			}
			idx := protocol.RegistryIndex{
				SchemaVersion: 1,
				UpdatedAt:     "2026-12-27T10:00:00Z",
				Plugins: []protocol.RegistryEntry{
					{
						ID:            "tavily",
						Name:          "Tavily",
						Kind:          protocol.KindDeclarative,
						Capabilities:  []string{protocol.CapSearch},
						Modes:         []string{"general"},
						LatestVersion: "2.0.0",
						Versions: []protocol.RegistryVersion{
							{
								Version:         "1.0.0",
								ProtocolVersion: protocol.VersionV1,
								PublishedAt:     "2026-12-26T10:00:00Z",
								Artifacts: []protocol.RegistryArtifact{
									{OS: "any", Arch: "any", URL: srv.URL + "/releases/tavily-1.0.0.zip", SHA256: v1Sum, Size: int64(len(v1Zip)), Format: "zip"},
								},
							},
							{
								Version:         "2.0.0",
								ProtocolVersion: protocol.VersionV1,
								PublishedAt:     "2026-12-27T10:00:00Z",
								Artifacts: []protocol.RegistryArtifact{
									{OS: "any", Arch: "any", URL: srv.URL + "/releases/tavily-2.0.0.zip", SHA256: v2Hash, Size: int64(len(v2Bytes)), Format: "zip"},
								},
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(idx)
		case "/releases/tavily-1.0.0.zip":
			_, _ = w.Write(v1Zip)
		case "/releases/tavily-2.0.0.zip":
			if useBadV2 {
				_, _ = w.Write(v2BadZip)
			} else {
				_, _ = w.Write(v2GoodZip)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	mgr := New(dir, "0.1.0", srv.Client())
	sourceURL := srv.URL + "/registry/index.json"

	// 1. Install pinned 1.0.0 succeeds.
	inst, err := mgr.Install(context.Background(), InstallRequest{
		Source:   sourceURL,
		PluginID: "tavily",
		Version:  "1.0.0",
	})
	if err != nil || inst.Manifest.Version != "1.0.0" {
		t.Fatalf("Install 1.0.0 failed: inst=%+v err=%v", inst, err)
	}

	// 2. Attempting upgrade to broken 2.0.0 MUST fail and preserve 1.0.0 untouched!
	if _, err := mgr.Install(context.Background(), InstallRequest{
		Source:   sourceURL,
		PluginID: "tavily",
		Version:  "2.0.0",
	}); err == nil {
		t.Fatal("upgrade to invalid spec 2.0.0 must fail")
	}
	cur, err := mgr.Get("tavily")
	if err != nil || cur.Manifest.Version != "1.0.0" {
		t.Fatalf("failed upgrade corrupted installed 1.0.0: cur=%+v err=%v", cur, err)
	}

	// 3. Valid 2.0.0 upgrade succeeds cleanly.
	useBadV2 = false
	upgraded, err := mgr.Install(context.Background(), InstallRequest{
		Source:   sourceURL,
		PluginID: "tavily",
		Version:  "2.0.0",
	})
	if err != nil || upgraded.Manifest.Version != "2.0.0" {
		t.Fatalf("upgrade to valid 2.0.0 failed: %+v err=%v", upgraded, err)
	}

	// 4. Remove deletes installation cleanly.
	if err := mgr.Remove("tavily"); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, err := mgr.Get("tavily"); err == nil {
		t.Fatal("removed plugin should no longer exist")
	}
}

func TestInstallRejectsSHA256MismatchAndZipSlip(t *testing.T) {
	// 1. SHA-256 mismatch via local file registry.
	regDir := t.TempDir()
	goodZip, _ := buildZipBytes(t, makeDeclarativePluginFiles("exa", "1.0.0", "https://api.exa.ai"))
	zipPath := filepath.Join(regDir, "exa-1.0.0.zip")
	if err := os.WriteFile(zipPath, goodZip, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := protocol.RegistryIndex{
		SchemaVersion: 1,
		UpdatedAt:     "2026-12-27T10:00:00Z",
		Plugins: []protocol.RegistryEntry{
			{
				ID:            "exa",
				Name:          "Exa",
				Kind:          protocol.KindDeclarative,
				Capabilities:  []string{protocol.CapSearch},
				Modes:         []string{"general"},
				LatestVersion: "1.0.0",
				Versions: []protocol.RegistryVersion{
					{
						Version:         "1.0.0",
						ProtocolVersion: protocol.VersionV1,
						PublishedAt:     "2026-12-27T10:00:00Z",
						Artifacts: []protocol.RegistryArtifact{
							{
								OS:     "any",
								Arch:   "any",
								URL:    "exa-1.0.0.zip",
								SHA256: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
								Size:   int64(len(goodZip)),
								Format: "zip",
							},
						},
					},
				},
			},
		},
	}
	idxBytes, _ := json.MarshalIndent(idx, "", "  ")
	idxPath := filepath.Join(regDir, "index.json")
	if err := os.WriteFile(idxPath, idxBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	dir := datadir.Resolved{Path: filepath.Join(t.TempDir(), "data"), Source: datadir.SourceFlag, IsOverride: true}
	mgr := New(dir, "0.1.0", nil)
	if _, err := mgr.Install(context.Background(), InstallRequest{Source: idxPath, PluginID: "exa"}); err == nil {
		t.Fatal("tampered SHA-256 must be rejected")
	}

	// 2. ZipSlip traversal via local ImportZip MUST be rejected.
	evilFiles := makeDeclarativePluginFiles("evil", "1.0.0", "https://example.com")
	evilFiles["../escape.txt"] = "owned"
	evilZip, _ := buildZipBytes(t, evilFiles)
	evilPath := filepath.Join(t.TempDir(), "evil.zip")
	if err := os.WriteFile(evilPath, evilZip, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ImportZip(context.Background(), evilPath, false); err == nil {
		t.Fatal("ZipSlip traversal archive must be rejected")
	}
}
