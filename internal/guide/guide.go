package guide

import (
	"fmt"
	"strings"

	euclisearch "eucli-search"
	"eucli-search/internal/exitcode"
)

// Topic describes one embedded offline guide chapter (single source of truth in docs/*.md).
type Topic struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	When    string `json:"when"`
	Path    string `json:"-"`
}

var catalog = []Topic{
	{
		Name:    "overview",
		Title:   "体系概览与核心契约",
		Summary: "零内置供应商定位、权威模式表、并发融合与故障转移、便携配置与双模输出",
		When:    "首次接触 esearch 或理解整体架构边界时",
		Path:    "docs/overview.md",
	},
	{
		Name:    "usage",
		Title:   "配置、搜索与安全写操作",
		Summary: "便携数据目录优先级、JSON 统一信封、语义退出码、多 Key 轮换与冷却管理",
		When:    "接入 AI Agent、脚本编排或配置供应商凭据时",
		Path:    "docs/usage.md",
	},
	{
		Name:    "dispatch",
		Title:   "调度策略体系与自定义编排指南",
		Summary: "五种内置派单算法、命名策略预设、供应商顺位/白名单、模式绑定与 O(1) 轮询游标",
		When:    "想自定义默认供应商顺位、按场景编排省钱/竞速/轮询策略时",
		Path:    "docs/dispatch.md",
	},
	{
		Name:    "protocol",
		Title:   "双模供应商插件协议（v1）",
		Summary: "declarative 声明式规范、executable stdio NDJSON 协议与静态商店索引安全契约",
		When:    "编写、调试或打包外部搜索供应商插件时",
		Path:    "docs/plugin-protocol.md",
	},
}

// List returns all registered embedded guide topics.
func List() []Topic {
	out := make([]Topic, len(catalog))
	copy(out, catalog)
	return out
}

// Read returns one embedded topic's metadata and cleaned Markdown body.
func Read(name string) (Topic, string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, t := range catalog {
		if t.Name == key {
			raw, err := euclisearch.DocsFS.ReadFile(t.Path)
			if err != nil {
				return Topic{}, "", exitcode.InternalErr(fmt.Sprintf("读取内嵌指南 %q 失败", key), err)
			}
			return t, cleanDocForCLI(string(raw)), nil
		}
	}
	names := make([]string, 0, len(catalog))
	for _, t := range catalog {
		names = append(names, t.Name)
	}
	return Topic{}, "", exitcode.NotFoundErr(
		"GUIDE_NOT_FOUND",
		fmt.Sprintf("指南主题 %q 不存在；可用主题：%s（或 all）", name, strings.Join(names, ", ")),
	)
}

// ReadAll concatenates all embedded guide chapters in catalog order.
func ReadAll() (string, error) {
	var b strings.Builder
	for i, t := range catalog {
		raw, err := euclisearch.DocsFS.ReadFile(t.Path)
		if err != nil {
			return "", exitcode.InternalErr(fmt.Sprintf("读取内嵌指南 %q 失败", t.Name), err)
		}
		if i > 0 {
			b.WriteString("\n\n---\n\n")
		}
		b.WriteString(strings.TrimSpace(cleanDocForCLI(string(raw))))
	}
	b.WriteByte('\n')
	return b.String(), nil
}

func cleanDocForCLI(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[0]), "> 归属：") {
		lines = lines[1:]
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}
