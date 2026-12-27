package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"eucli-search-devtools/common/toolutil"
)

var nonNanoJSONUnitSuffixes = []string{
	"Ms", "_ms",
	"Millis", "_millis",
	"Milliseconds", "_milliseconds",
	"Sec", "_sec",
	"Secs", "_secs",
	"Seconds", "_seconds",
}

func isInvariantSkipDir(name string) bool {
	if toolutil.IsIgnoredWalkDir(name) {
		return true
	}
	switch name {
	case "testdata", "build", "out", "coverage":
		return true
	default:
		return false
	}
}

// auditCodeInvariants scans all non-test Go files for zero-false-positive AST bug-class invariants.
func auditCodeInvariants(absRoot string) (ScanStats, []toolutil.Finding) {
	var stats ScanStats
	var findings []toolutil.Finding

	_ = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != absRoot && isInvariantSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		stats.GoFiles++
		findings = append(findings, inspectGoFileInvariants(p, relSlash)...)
		return nil
	})
	toolutil.SortFindings(findings)
	return stats, findings
}

func inspectGoFileInvariants(absPath, relSlash string) []toolutil.Finding {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absPath, nil, 0)
	if err != nil {
		return nil
	}
	aliases := toolutil.BuildGoImportAliasMap(file)
	var findings []toolutil.Finding
	findings = append(findings, checkDurationJSONUnitTags(fset, file, relSlash, aliases)...)
	if isCLICommandFile(relSlash) {
		findings = append(findings, checkCLIJSONWriteDirectlyReturned(fset, file, relSlash)...)
	}
	return findings
}

func checkDurationJSONUnitTags(fset *token.FileSet, file *ast.File, relSlash string, aliases map[string]string) []toolutil.Finding {
	var findings []toolutil.Finding
	ast.Inspect(file, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, field := range st.Fields.List {
			if !isTimeDurationType(field.Type, aliases) || field.Tag == nil {
				continue
			}
			jsonKey, hasBadSuffix := extractMismatchedDurationJSONKey(field.Tag.Value)
			if !hasBadSuffix {
				continue
			}
			findings = append(findings, toolutil.Finding{
				RuleID:  "INV-01",
				File:    relSlash,
				Line:    fset.Position(field.Pos()).Line,
				Message: fmt.Sprintf("time.Duration 字段携带非纳秒 JSON 单位标签 %q（Go 会默认序列化为纳秒）", jsonKey),
				FixHint: "对外输出层请改用 int64 并显式调用 .Milliseconds()/.Seconds()，或将内部 time.Duration 字段标记为 json:\"-\"",
			})
		}
		return true
	})
	return findings
}

func isTimeDurationType(expr ast.Expr, aliases map[string]string) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Duration" {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return aliases[ident.Name] == "time"
}

func extractMismatchedDurationJSONKey(rawTagLit string) (string, bool) {
	unquoted, err := strconv.Unquote(rawTagLit)
	if err != nil {
		return "", false
	}
	jsonTag := reflect.StructTag(unquoted).Get("json")
	if jsonTag == "" || jsonTag == "-" {
		return "", false
	}
	key, _, _ := strings.Cut(jsonTag, ",")
	if key == "" || key == "-" {
		return "", false
	}
	for _, suf := range nonNanoJSONUnitSuffixes {
		if strings.HasSuffix(key, suf) {
			return key, true
		}
	}
	return "", false
}

func isCLICommandFile(relSlash string) bool {
	if !strings.HasPrefix(relSlash, "internal/cli/") {
		return false
	}
	base := filepath.Base(relSlash)
	return base != "app.go"
}

func checkCLIJSONWriteDirectlyReturned(fset *token.FileSet, file *ast.File, relSlash string) []toolutil.Finding {
	var findings []toolutil.Finding
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok && isJSONWriteCall(call) {
			if !isDirectReturnResult(stack) {
				findings = append(findings, toolutil.Finding{
					RuleID:  "INV-02",
					File:    relSlash,
					Line:    fset.Position(call.Pos()).Line,
					Message: "CLI 子命令调用 writeJSON/writeJSONRaw 后未通过 return 直接结束（易触发后续返回错误导致 stdout 双 JSON 拼接）",
					FixHint: "请先完成所有失败判定（失败分支直接返回 exitcode 错误），成功分支仅用 `return a.writeJSON(...)` 结束",
				})
			}
		}
		stack = append(stack, n)
		return true
	})
	return findings
}

func isJSONWriteCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	return sel.Sel.Name == "writeJSON" || sel.Sel.Name == "writeJSONRaw"
}

func isDirectReturnResult(ancestors []ast.Node) bool {
	if len(ancestors) == 0 {
		return false
	}
	_, ok := ancestors[len(ancestors)-1].(*ast.ReturnStmt)
	return ok
}
