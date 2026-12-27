package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"eucli-search-devtools/common/toolutil"
)

type securityPolicyReport struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Passed  bool   `json:"passed"`
	Pattern string `json:"pattern"`
	Output  string `json:"output,omitempty"`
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

	fs := flag.NewFlagSet("verify-security-policy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "目标仓库根目录")
	asJSON := fs.Bool("json", false, "以结构化 JSON 输出检查结果")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintf(stdout, "用法: verify-security-policy [--root <DIR>] [--json] [--help]\n\n执行本仓安全策略双面判定门禁（SSRF 守卫与 TUN Fake-IP 防误杀、ZipSlip 路径穿越拦截与全量密钥脱敏）。\n")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "[verify-security-policy] 不支持额外位置参数: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	absRoot, err := toolutil.ResolveExistingDir(*root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-security-policy] %v\n", err)
		return 2
	}

	const pattern = "^TestSecurityPolicy"
	cmd := exec.Command("go", "test", "-count=1", "-v", "-run", pattern, "./internal/...", "./tests/...")
	cmd.Dir = absRoot
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()
	rawOut := strings.TrimSpace(buf.String())

	// Guard against silent zero-test pass: at least one TestSecurityPolicy case MUST execute.
	executedAny := strings.Contains(rawOut, "=== RUN   TestSecurityPolicy")
	passed := runErr == nil && executedAny

	if *asJSON {
		rep := securityPolicyReport{
			Name:    "verify-security-policy",
			Title:   "安全策略双面判定门禁",
			Status:  "passed",
			Passed:  passed,
			Pattern: pattern,
			Output:  rawOut,
		}
		if !passed {
			rep.Status = "failed"
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rep); err != nil {
			_, _ = fmt.Fprintf(stderr, "[verify-security-policy] 编码 JSON 失败: %v\n", err)
			return 1
		}
		if !passed {
			return 1
		}
		return 0
	}

	if !passed {
		if !executedAny && runErr == nil {
			_, _ = fmt.Fprintf(stderr, "[verify-security-policy] FAIL: 未匹配到任何 %s 安全策略测试用例\n%s\n", pattern, rawOut)
		} else {
			_, _ = fmt.Fprintf(stderr, "[verify-security-policy] FAIL: %v\n%s\n", runErr, rawOut)
		}
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "[verify-security-policy] PASS (SSRF/TUN-FakeIP + ZipSlip + Redact)\n")
	return 0
}
