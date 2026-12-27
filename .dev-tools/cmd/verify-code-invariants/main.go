package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"eucli-search-devtools/common/toolutil"
)

// ScanStats summarizes how many non-test Go source files were inspected.
type ScanStats struct {
	GoFiles int `json:"goFiles"`
}

type invariantsReport struct {
	Name     string             `json:"name"`
	Title    string             `json:"title"`
	Status   string             `json:"status"`
	Passed   bool               `json:"passed"`
	Scanned  ScanStats          `json:"scanned"`
	Findings []toolutil.Finding `json:"findings,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("verify-code-invariants", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "目标仓库根目录")
	asJSON := fs.Bool("json", false, "以结构化 JSON 输出检查结果")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintf(stdout, "用法: verify-code-invariants [--root <DIR>] [--json] [--help]\n\n执行高信噪比 Go AST 代码不变量门禁（INV-01 禁止 time.Duration 携带非纳秒 JSON 单位后缀；INV-02 禁止 CLI 写入 JSON 后未立即返回导致双信封）。\n")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "[verify-code-invariants] 不支持额外位置参数: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	absRoot, err := toolutil.ResolveExistingDir(*root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-code-invariants] %v\n", err)
		return 2
	}

	stats, findings := auditCodeInvariants(absRoot)
	if *asJSON {
		return emitJSONReport(stats, findings, stdout, stderr)
	}
	return emitHumanReport(stats, findings, stdout, stderr)
}

func emitJSONReport(stats ScanStats, findings []toolutil.Finding, stdout, stderr io.Writer) int {
	rep := invariantsReport{
		Name:     "verify-code-invariants",
		Title:    "高信噪比代码不变量静态门禁",
		Status:   "passed",
		Passed:   true,
		Scanned:  stats,
		Findings: findings,
	}
	code := 0
	if len(findings) > 0 {
		rep.Status = "failed"
		rep.Passed = false
		code = 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rep); err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-code-invariants] 编码 JSON 失败: %v\n", err)
		return 1
	}
	return code
}

func emitHumanReport(stats ScanStats, findings []toolutil.Finding, stdout, stderr io.Writer) int {
	if len(findings) > 0 {
		for _, f := range findings {
			_, _ = fmt.Fprintf(stderr, "%s\n", f.String())
		}
		_, _ = fmt.Fprintf(stderr, "[verify-code-invariants] FAIL (%d findings)\n", len(findings))
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "[verify-code-invariants] PASS (go=%d, rules=INV-01/INV-02, 0 findings)\n", stats.GoFiles)
	return 0
}
