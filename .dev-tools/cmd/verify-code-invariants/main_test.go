package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyCodeInvariantsPassesOnRealRepo(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--root", repoRoot, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected real repo to pass verify-code-invariants, got exit=%d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())
	}
	var rep invariantsReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if !rep.Passed || rep.Scanned.GoFiles == 0 || len(rep.Findings) != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestVerifyCodeInvariantsCatchesDurationJSONUnitMismatchAndAllowsSafePatterns(t *testing.T) {
	dir := t.TempDir()
	badSrc := `package sample
import "time"
type BadSpec struct {
	AttemptBudget time.Duration ` + "`json:\"attemptBudgetMs\"`" + `
	RetryAfter    *time.Duration ` + "`json:\"retry_seconds,omitempty\"`" + `
}
`
	goodSrc := `package sample
import "time"
type GoodSpec struct {
	AttemptBudget   time.Duration ` + "`json:\"-\"`" + `
	InternalTimeout time.Duration
	AttemptBudgetMs int64 ` + "`json:\"attemptBudgetMs\"`" + `
	TimeoutSeconds  int   ` + "`json:\"timeout_seconds\"`" + `
}
`
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(badSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "good.go"), []byte(goodSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	_, findings := auditCodeInvariants(dir)
	if len(findings) != 2 {
		t.Fatalf("expected exactly 2 INV-01 findings (and 0 false positives on good.go), got %d: %+v", len(findings), findings)
	}
	for _, f := range findings {
		if f.RuleID != "INV-01" || f.File != "bad.go" {
			t.Fatalf("unexpected finding: %+v", f)
		}
	}
}

func TestVerifyCodeInvariantsCatchesNonReturnedCLIWriteJSONAndAllowsDirectReturn(t *testing.T) {
	dir := t.TempDir()
	cliDir := filepath.Join(dir, "internal", "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}

	badCLI := `package cli
func (a *app) cmdBad() error {
	if a.jsonMode {
		if err := a.writeJSON(nil); err != nil {
			return err
		}
		return a.fail()
	}
	return nil
}
`
	goodCLI := `package cli
func (a *app) cmdGood() error {
	if a.jsonMode {
		if a.failed {
			return a.fail()
		}
		return a.writeJSON(nil)
	}
	return nil
}
`
	// app.go itself is exempted because Run() owns top-level error JSON emission.
	appGo := `package cli
func Run() {
	_ = app.writeJSONRaw(nil)
}
`
	if err := os.WriteFile(filepath.Join(cliDir, "cmd_bad.go"), []byte(badCLI), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "cmd_good.go"), []byte(goodCLI), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "app.go"), []byte(appGo), 0o644); err != nil {
		t.Fatal(err)
	}

	_, findings := auditCodeInvariants(dir)
	if len(findings) != 1 || findings[0].RuleID != "INV-02" || !strings.HasSuffix(findings[0].File, "cmd_bad.go") {
		t.Fatalf("expected exactly 1 INV-02 finding in cmd_bad.go, got %+v", findings)
	}
}
