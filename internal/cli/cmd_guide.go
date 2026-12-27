package cli

import (
	"fmt"
	"strings"

	"eucli-search/internal/exitcode"
	"eucli-search/internal/guide"
)

func (a *appContext) cmdGuide(args []string) error {
	var pos []string
	afterDoubleDash := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(args, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "guide")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("guide 不支持参数 %q", arg))
			}
			continue
		}
		pos = append(pos, arg)
	}

	if len(pos) > 1 {
		return exitcode.InvalidArg(fmt.Sprintf("guide 最多接受 1 个主题名，收到多余参数 %q", pos[1]))
	}
	if len(pos) == 0 {
		return a.renderGuideIndex()
	}

	name := strings.ToLower(strings.TrimSpace(pos[0]))
	if strings.HasPrefix(name, "plugin:") {
		pluginID := strings.TrimSpace(strings.TrimPrefix(name, "plugin:"))
		if pluginID == "" {
			return exitcode.InvalidArg("请指定插件 ID（用法: esearch guide plugin:<插件ID>）")
		}
		return a.renderPluginGuide(pluginID)
	}
	if name == "all" {
		body, err := guide.ReadAll()
		if err != nil {
			return err
		}
		if a.jsonMode {
			return a.writeJSON(map[string]any{"topic": "all", "content": body})
		}
		_, _ = fmt.Fprint(a.stdout, body)
		return nil
	}

	topic, body, err := guide.Read(name)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"topic": topic, "content": body})
	}
	_, _ = fmt.Fprint(a.stdout, body)
	return nil
}

func (a *appContext) renderGuideIndex() error {
	topics := guide.List()
	pluginGuides := a.listInstalledPluginGuides()
	if a.jsonMode {
		return a.writeJSON(map[string]any{"topics": topics, "pluginGuides": pluginGuides})
	}
	_, _ = fmt.Fprintln(a.stdout, "主程序离线指南主题（传 <主题名> 阅读全文，或传 all 顺序读主程序全集）：")
	for _, t := range topics {
		_, _ = fmt.Fprintf(a.stdout, "  %-16s %s —— %s\n", t.Name, t.Title, t.Summary)
	}
	if len(pluginGuides) > 0 {
		_, _ = fmt.Fprintln(a.stdout, "\n已安装插件实战指南（传 plugin:<插件ID> 阅读全文，查参数表请用 esearch plugin help <插件ID>）：")
		for _, pg := range pluginGuides {
			_, _ = fmt.Fprintf(a.stdout, "  %-16s %s —— %s\n", pg.Name, pg.Title, pg.Summary)
		}
	}
	return nil
}
