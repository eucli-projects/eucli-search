package protocol

import "testing"

func TestSemVerAndCompatibilityRange(t *testing.T) {
	v1, err := ParseSemVer("0.1.0")
	if err != nil {
		t.Fatalf("ParseSemVer failed: %v", err)
	}
	v2, err := ParseSemVer("0.2.0")
	if err != nil {
		t.Fatalf("ParseSemVer failed: %v", err)
	}
	if v1.Compare(v2) >= 0 {
		t.Fatalf("expected 0.1.0 < 0.2.0")
	}
	if _, err := ParseSemVer("0.1"); err == nil {
		t.Fatal("2-segment version must be rejected")
	}

	compat := Compatibility{MinimumVersion: "0.1.0", MaximumVersionExclusive: "0.2.0"}
	if err := compat.Check("0.1.0"); err != nil {
		t.Fatalf("lower inclusive bound should pass: %v", err)
	}
	if err := compat.Check("0.1.9"); err != nil {
		t.Fatalf("in-range version should pass: %v", err)
	}
	if err := compat.Check("0.2.0"); err == nil {
		t.Fatal("exclusive upper bound 0.2.0 must fail")
	}
	if err := compat.Check("0.0.9"); err == nil {
		t.Fatal("below lower bound 0.0.9 must fail")
	}
}

func TestManifestValidationRules(t *testing.T) {
	validDecl := Manifest{
		ProtocolVersion: VersionV1,
		ID:              "tavily",
		Name:            "Tavily",
		Version:         "1.0.0",
		Kind:            KindDeclarative,
		Capabilities:    []string{CapSearch, CapExtract},
		Modes:           []string{"general", "news", "extract"},
		Limits:          LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
	}
	if err := validDecl.Validate(); err != nil {
		t.Fatalf("valid declarative manifest failed: %v", err)
	}

	badProto := validDecl
	badProto.ProtocolVersion = 2
	if err := badProto.Validate(); err == nil {
		t.Fatal("unsupported protocolVersion must fail")
	}

	badID := validDecl
	badID.ID = "../evil"
	if err := badID.Validate(); err == nil {
		t.Fatal("path traversal plugin ID must fail")
	}

	declWithBins := validDecl
	declWithBins.Binaries = []BinaryTarget{{GOOS: "linux", GOARCH: "amd64", Path: "bin/x"}}
	if err := declWithBins.Validate(); err == nil {
		t.Fatal("declarative manifest with binaries must fail")
	}

	validExec := Manifest{
		ProtocolVersion: VersionV1,
		ID:              "zhihu",
		Name:            "Zhihu",
		Version:         "1.0.0",
		Kind:            KindExecutable,
		Capabilities:    []string{CapSearch},
		Modes:           []string{"community", "general"},
		Limits:          LimitsSpec{DefaultMaxResults: 5, MaxResults: 20},
		Binaries:        []BinaryTarget{{GOOS: "windows", GOARCH: "amd64", Path: "bin/zhihu.exe"}},
		StopTimeoutMs:   2000,
	}
	if err := validExec.Validate(); err != nil {
		t.Fatalf("valid executable manifest failed: %v", err)
	}

	badExecPath := validExec
	badExecPath.Binaries = []BinaryTarget{{GOOS: "windows", GOARCH: "amd64", Path: "../escape.exe"}}
	if err := badExecPath.Validate(); err == nil {
		t.Fatal("executable binary traversal path must fail")
	}
}

func TestRegistryIndexValidation(t *testing.T) {
	validSum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	idx := RegistryIndex{
		SchemaVersion: 1,
		UpdatedAt:     "2026-12-27T10:00:00Z",
		Plugins: []RegistryEntry{
			{
				ID:            "tavily",
				Name:          "Tavily",
				Kind:          KindDeclarative,
				Capabilities:  []string{CapSearch},
				Modes:         []string{"general"},
				LatestVersion: "1.0.0",
				Versions: []RegistryVersion{
					{
						Version:         "1.0.0",
						ProtocolVersion: VersionV1,
						PublishedAt:     "2026-12-27T10:00:00Z",
						Artifacts: []RegistryArtifact{
							{OS: "any", Arch: "any", URL: "https://example.com/tavily.zip", SHA256: validSum, Size: 128, Format: "zip"},
						},
					},
				},
			},
		},
	}
	if err := idx.Validate(); err != nil {
		t.Fatalf("valid registry index failed: %v", err)
	}

	badSum := idx
	badSum.Plugins = append([]RegistryEntry(nil), idx.Plugins...)
	badSum.Plugins[0].Versions = []RegistryVersion{
		{
			Version:         "1.0.0",
			ProtocolVersion: VersionV1,
			PublishedAt:     "2026-12-27T10:00:00Z",
			Artifacts:       []RegistryArtifact{{OS: "any", Arch: "any", URL: "https://example.com/x.zip", SHA256: "short", Size: 10}},
		},
	}
	if err := badSum.Validate(); err == nil {
		t.Fatal("invalid SHA-256 in index must fail")
	}
}
