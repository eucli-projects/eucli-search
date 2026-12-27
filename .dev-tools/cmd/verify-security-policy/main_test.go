package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifySecurityPolicyPassesOnRealRepo(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--root", repoRoot}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "[verify-security-policy] PASS") {
		t.Fatalf("unexpected human output:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--root", repoRoot, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected --json exit 0, got %d\nstderr=%s", code, stderr.String())
	}
	var rep securityPolicyReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if rep.Name != "verify-security-policy" || rep.Status != "passed" || !rep.Passed {
		t.Fatalf("unexpected report: %+v", rep)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--bad-flag"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit 2 on unknown flag, got %d", code)
	}
}
