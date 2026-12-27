package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-search/internal/exitcode"
	"eucli-search/internal/pluginmgr"
	"eucli-search/internal/protocol"
	"eucli-search/internal/store"
)

func (a *appContext) cmdPlugin(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdPluginList(rest)
	case "catalog":
		return a.cmdPluginCatalog(rest)
	case "info":
		return a.cmdPluginInfo(rest)
	case "help":
		return a.cmdPluginHelp(rest)
	case "guide":
		return a.cmdPluginGuide(rest)
	case "install":
		return a.cmdPluginInstall(rest)
	case "update":
		return a.cmdPluginUpdate(rest)
	case "import":
		return a.cmdPluginImport(rest)
	case "remove":
		return a.cmdPluginRemove(rest)
	case "enable":
		return a.cmdPluginToggle(rest, true)
	case "disable":
		return a.cmdPluginToggle(rest, false)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("plugin 未知子命令 %q", sub))
	}
}

func (a *appContext) cmdPluginList(rest []string) error {
	for i := 0; i < len(rest); i++ {
		name, inline, hasInline := splitFlag(rest[i])
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "plugin")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("plugin list 不支持参数 %q", rest[i]))
		}
	}
	st, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	installed, err := mgr.ListInstalled()
	if err != nil {
		return err
	}
	type itemView struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Version      string   `json:"version"`
		Kind         string   `json:"kind"`
		Enabled      bool     `json:"enabled"`
		HasKey       bool     `json:"hasKey"`
		Capabilities []string `json:"capabilities"`
		Modes        []string `json:"modes"`
	}
	rows := make([]itemView, 0, len(installed))
	for _, p := range installed {
		pcfg := cfg.ProviderConfig(p.Manifest.ID)
		rows = append(rows, itemView{
			ID:           p.Manifest.ID,
			Name:         p.Manifest.Name,
			Version:      p.Manifest.Version,
			Kind:         p.Manifest.Kind,
			Enabled:      pcfg.IsEnabled(),
			HasKey:       len(cfg.ResolveAPIKeys(p.Manifest)) > 0,
			Capabilities: p.Manifest.Capabilities,
			Modes:        p.Manifest.Modes,
		})
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"plugins": rows})
	}
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "当前尚未安装任何供应商插件（可运行 esearch plugin catalog 查看内置源列表）")
		return nil
	}
	for _, r := range rows {
		state := "enabled"
		if !r.Enabled {
			state = "disabled"
		}
		_, _ = fmt.Fprintf(a.stdout, "%-12s v%-8s %-11s %-8s key=%v modes=[%s]\n",
			r.ID, r.Version, r.Kind, state, r.HasKey, strings.Join(r.Modes, ","))
	}
	return nil
}

func (a *appContext) cmdPluginCatalog(rest []string) error {
	sourceOverride := ""
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		name, inline, hasInline := splitFlag(arg)
		switch name {
		case "--source":
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			sourceOverride = raw
		default:
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "plugin")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("plugin catalog 不支持参数 %q", arg))
			}
		}
	}
	st, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	source := sourceOverride
	if source == "" {
		source = cfg.EffectiveRegistrySource()
	}
	idx, err := mgr.FetchIndex(context.Background(), source)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"source": source, "index": idx})
	}
	_, _ = fmt.Fprintf(a.stdout, "插件商店源: %s（更新于 %s，共 %d 款）\n", source, idx.UpdatedAt, len(idx.Plugins))
	for _, p := range idx.Plugins {
		_, _ = fmt.Fprintf(a.stdout, "  %-12s v%-8s %-11s %s\n", p.ID, p.LatestVersion, p.Kind, p.Description)
	}
	return nil
}

func (a *appContext) cmdPluginInfo(rest []string) error {
	pos, wantHelp, err := a.parseSinglePositional(rest, "plugin info")
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	_, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	inst, err := mgr.Get(pos)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(inst)
	}
	_, _ = fmt.Fprintf(a.stdout, "ID: %s\n名称: %s\n版本: %s\n类型: %s\n能力: %s\n模式: %s\n专属选项: %d 项（详情运行 esearch plugin help %s）\n实战指南: %v\n目录: %s\n",
		inst.Manifest.ID, inst.Manifest.Name, inst.Manifest.Version, inst.Manifest.Kind,
		strings.Join(inst.Manifest.Capabilities, ", "), strings.Join(inst.Manifest.Modes, ", "),
		len(inst.Manifest.Options), inst.Manifest.ID, inst.HasGuide, inst.Dir)
	return nil
}

type pluginActionFlags struct {
	source  string
	version string
	all     bool
	dryRun  bool
	pos     []string
}

func (a *appContext) parsePluginActionFlags(rest []string, cmdName string, allowVersion, allowAll, allowSource bool) (pluginActionFlags, bool, error) {
	var out pluginActionFlags
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			out.pos = append(out.pos, arg)
			continue
		}
		wantHelp, err := a.applyPluginActionFlag(rest, &i, arg, cmdName, allowVersion, allowAll, allowSource, &out)
		if err != nil || wantHelp {
			return out, wantHelp, err
		}
	}
	return out, false, nil
}

func (a *appContext) applyPluginActionFlag(rest []string, idx *int, arg, cmdName string, allowVersion, allowAll, allowSource bool, out *pluginActionFlags) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch {
	case allowSource && name == "--source":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.source = raw
		return false, nil
	case allowVersion && name == "--version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.version = raw
		return false, nil
	case allowAll && name == "--all":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.all = val
		return false, nil
	case name == "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.dryRun = val
		return false, nil
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil || wantHelp {
			return wantHelp, err
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", cmdName, arg))
		}
		return false, nil
	}
}

func (a *appContext) cmdPluginInstall(rest []string) error {
	flags, wantHelp, err := a.parsePluginActionFlags(rest, "plugin install", true, false, true)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	if len(flags.pos) != 1 {
		return exitcode.InvalidArg("plugin install 需要且仅需 1 个插件 ID")
	}
	st, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	source := flags.source
	if source == "" {
		source = cfg.EffectiveRegistrySource()
	}
	inst, err := mgr.Install(context.Background(), pluginmgr.InstallRequest{
		Source:   source,
		PluginID: flags.pos[0],
		Version:  flags.version,
		DryRun:   flags.dryRun,
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": flags.dryRun, "plugin": inst})
	}
	if flags.dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 插件 %s@%s 校验与探针通过（未写入插件目录）\n", inst.Manifest.ID, inst.Manifest.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已安装插件 %s@%s（类型=%s）\n", inst.Manifest.ID, inst.Manifest.Version, inst.Manifest.Kind)
	return nil
}

func (a *appContext) cmdPluginUpdate(rest []string) error {
	flags, wantHelp, err := a.parsePluginActionFlags(rest, "plugin update", false, true, true)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	st, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	source := flags.source
	if source == "" {
		source = cfg.EffectiveRegistrySource()
	}
	targets := flags.pos
	if flags.all || len(targets) == 0 {
		installed, err := mgr.ListInstalled()
		if err != nil {
			return err
		}
		targets = make([]string, 0, len(installed))
		for _, p := range installed {
			targets = append(targets, p.Manifest.ID)
		}
	}
	updated := make([]pluginmgr.InstalledPlugin, 0, len(targets))
	for _, id := range targets {
		inst, err := mgr.Install(context.Background(), pluginmgr.InstallRequest{
			Source:   source,
			PluginID: id,
			DryRun:   flags.dryRun,
		})
		if err != nil {
			return err
		}
		updated = append(updated, inst)
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": flags.dryRun, "updated": updated})
	}
	for _, inst := range updated {
		_, _ = fmt.Fprintf(a.stdout, "已更新插件 %s -> v%s\n", inst.Manifest.ID, inst.Manifest.Version)
	}
	return nil
}

func (a *appContext) cmdPluginImport(rest []string) error {
	flags, wantHelp, err := a.parsePluginActionFlags(rest, "plugin import", false, false, false)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	if len(flags.pos) != 1 {
		return exitcode.InvalidArg("plugin import 需要且仅需 1 个本地 ZIP 路径")
	}
	_, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	inst, err := mgr.ImportZip(context.Background(), flags.pos[0], flags.dryRun)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": flags.dryRun, "plugin": inst})
	}
	_, _ = fmt.Fprintf(a.stdout, "已导入插件 %s@%s（类型=%s）\n", inst.Manifest.ID, inst.Manifest.Version, inst.Manifest.Kind)
	return nil
}

func (a *appContext) cmdPluginRemove(rest []string) error {
	id, wantHelp, err := a.parseSinglePositional(rest, "plugin remove")
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	_, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	if err := mgr.Remove(id); err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"removed": id})
	}
	_, _ = fmt.Fprintf(a.stdout, "已卸载插件 %s\n", id)
	return nil
}

func (a *appContext) cmdPluginToggle(rest []string, enabled bool) error {
	label := "plugin enable"
	if !enabled {
		label = "plugin disable"
	}
	id, wantHelp, err := a.parseSinglePositional(rest, label)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	cleanID := strings.ToLower(strings.TrimSpace(id))
	if err := protocol.ValidatePluginID(cleanID); err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	st, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	if _, err := mgr.Get(cleanID); err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		MutateProviders: func(m map[string]store.ProviderSettings) error {
			cur := m[cleanID]
			b := enabled
			cur.Enabled = &b
			m[cleanID] = cur
			return nil
		},
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"pluginId": cleanID, "enabled": enabled, "configVersion": saved.Version})
	}
	_, _ = fmt.Fprintf(a.stdout, "已将插件 %s 设为 enabled=%v\n", cleanID, enabled)
	return nil
}

func (a *appContext) parseSinglePositional(rest []string, cmdName string) (string, bool, error) {
	var pos []string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return "", false, err
			}
			if wantHelp {
				return "", true, nil
			}
			if !handled {
				return "", false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", cmdName, arg))
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) != 1 {
		return "", false, exitcode.InvalidArg(fmt.Sprintf("%s 需要且仅需 1 个参数", cmdName))
	}
	return pos[0], false, nil
}
