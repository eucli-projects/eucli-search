package cli

import (
	"fmt"
	"sort"
	"strings"

	"eucli-search/internal/dispatch"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/registry"
	"eucli-search/internal/store"
)

func (a *appContext) cmdStrategy(args []string) error {
	sub := "list"
	rest := args
	if len(args) > 0 {
		first := args[0]
		if first == "-h" || first == "--help" {
			return printSubcommandHelp(a.stdout, "strategy")
		}
		if !strings.HasPrefix(first, "-") {
			sub = strings.ToLower(first)
			rest = args[1:]
		}
	}
	switch sub {
	case "list":
		return a.cmdStrategyList(rest)
	case "show":
		return a.cmdStrategyShow(rest)
	case "set":
		return a.cmdStrategySet(rest)
	case "remove":
		return a.cmdStrategyRemove(rest)
	case "default":
		return a.cmdStrategyDefault(rest)
	case "bind":
		return a.cmdStrategyBind(rest)
	case "unbind":
		return a.cmdStrategyUnbind(rest)
	case "cursors":
		return a.cmdStrategyCursors(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("strategy 未知子命令 %q（支持 list / show / set / remove / default / bind / unbind / cursors）", sub))
	}
}

func (a *appContext) cmdStrategyList(rest []string) error {
	for i := 0; i < len(rest); i++ {
		name, inline, hasInline := splitFlag(rest[i])
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "strategy")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("strategy list 不支持参数 %q", rest[i]))
		}
	}

	st, _, _, resolved, err := a.openRuntime()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	cursors, err := dispatch.NewCursorStore(resolved).List()
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"builtin":         registry.BuiltinStrategies(),
			"defaultStrategy": cfg.DefaultStrategy,
			"modeStrategies":  cfg.ModeStrategies,
			"strategies":      cfg.Strategies,
			"cursors":         cursors,
		})
	}

	_, _ = fmt.Fprintln(a.stdout, "内置调度算法:")
	for _, spec := range registry.BuiltinStrategies() {
		_, _ = fmt.Fprintf(a.stdout, "  %-12s %s\n", spec.Strategy, spec.Summary)
	}
	defLabel := cfg.DefaultStrategy
	if defLabel == "" {
		defLabel = "(未指定，按各模式内置默认算法)"
	}
	_, _ = fmt.Fprintf(a.stdout, "\n全局默认策略: %s\n", defLabel)
	if len(cfg.ModeStrategies) > 0 {
		modes := sortedKeys(cfg.ModeStrategies)
		_, _ = fmt.Fprintln(a.stdout, "模式绑定:")
		for _, m := range modes {
			_, _ = fmt.Fprintf(a.stdout, "  %-12s -> %s\n", m, cfg.ModeStrategies[m])
		}
	}
	_, _ = fmt.Fprintln(a.stdout, "\n自定义命名策略:")
	if len(cfg.Strategies) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "  (暂无自定义策略；使用 esearch strategy set 创建，完整指南见 esearch guide dispatch)")
		return nil
	}
	names := sortedProfileKeys(cfg.Strategies)
	for _, name := range names {
		p := cfg.Strategies[name]
		modeTag := "容灾补位"
		if p.Strict {
			modeTag = "严格白名单"
		}
		_, _ = fmt.Fprintf(a.stdout, "  %-16s alg=%-11s providers=[%s] (%s)",
			name, p.Strategy, strings.Join(p.Providers, ","), modeTag)
		if p.Sources > 0 {
			_, _ = fmt.Fprintf(a.stdout, " sources=%d", p.Sources)
		}
		if p.Description != "" {
			_, _ = fmt.Fprintf(a.stdout, "  %s", p.Description)
		}
		_, _ = fmt.Fprintln(a.stdout)
	}
	return nil
}

func (a *appContext) cmdStrategyShow(rest []string) error {
	name, wantHelp, err := a.parseOneStrategyPositional(rest, "strategy show")
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	st, mgr, _, resolved, err := a.openRuntime()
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
	enabledIDs := make([]string, 0, len(installed))
	for _, inst := range installed {
		if cfg.ProviderConfig(inst.Manifest.ID).IsEnabled() {
			enabledIDs = append(enabledIDs, inst.Manifest.ID)
		}
	}
	sort.Strings(enabledIDs)

	if registry.IsBuiltinStrategy(name) {
		for _, spec := range registry.BuiltinStrategies() {
			if string(spec.Strategy) == name {
				if a.jsonMode {
					return a.writeJSON(map[string]any{"kind": "builtin", "spec": spec, "effectiveProviders": enabledIDs})
				}
				_, _ = fmt.Fprintf(a.stdout, "内置调度算法: %s\n说明: %s\n适用场景: %s\n当前已启用供应商: [%s]\n",
					spec.Strategy, spec.Summary, spec.WhenToUse, strings.Join(enabledIDs, ", "))
				return nil
			}
		}
	}

	prof, ok := cfg.Strategies[name]
	if !ok {
		return exitcode.NotFoundErr("STRATEGY_NOT_FOUND", fmt.Sprintf("调度策略 %q 不存在（运行 esearch strategy list 查看）", name))
	}
	preview, warnings := dispatch.OrderIDs(enabledIDs, prof.Providers, prof.Strict)
	if len(prof.Providers) == 0 {
		preview = enabledIDs
	}
	cursors, _ := dispatch.NewCursorStore(resolved).List()
	var cursor *dispatch.CursorSnapshot
	for i := range cursors {
		if cursors[i].Scope == "preset:"+name {
			c := cursors[i]
			cursor = &c
			break
		}
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"kind":               "custom",
			"name":               name,
			"profile":            prof,
			"isDefault":          cfg.DefaultStrategy == name,
			"effectiveProviders": preview,
			"warnings":           warnings,
			"cursor":             cursor,
		})
	}
	_, _ = fmt.Fprintf(a.stdout, "策略名称: %s\n底层算法: %s\n首选顺位: [%s]\n名单模式: %v\n并发源数: %d\n描述说明: %s\n当前本机实效顺位预览: [%s]\n",
		name, prof.Strategy, strings.Join(prof.Providers, ", "), strictLabel(prof.Strict), prof.Sources, prof.Description, strings.Join(preview, " -> "))
	if cursor != nil {
		_, _ = fmt.Fprintf(a.stdout, "当前轮询游标: nextIndex=%d（更新于 %s）\n", cursor.NextIndex, cursor.UpdatedAt.Format("2006-01-02T15:04:05Z"))
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintf(a.stdout, "[提示] %s\n", w)
	}
	return nil
}

type strategySetArgs struct {
	name         string
	algorithm    string
	providersSet bool
	providers    []string
	strictSet    bool
	strict       bool
	sourcesSet   bool
	sources      int
	descSet      bool
	desc         string
	expectedVer  *int
	dryRun       bool
}

func (a *appContext) cmdStrategySet(rest []string) error {
	parsed, wantHelp, err := a.parseStrategySetArgs(rest)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	if err := dispatch.ValidateName(parsed.name); err != nil {
		return exitcode.InvalidArg(err.Error())
	}

	st, _, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: parsed.expectedVer,
		DryRun:          parsed.dryRun,
		MutateStrategies: func(m map[string]dispatch.Profile) error {
			cur := m[parsed.name]
			if parsed.algorithm != "" {
				cur.Strategy = parsed.algorithm
			}
			if parsed.providersSet {
				cur.Providers = parsed.providers
			}
			if parsed.strictSet {
				cur.Strict = parsed.strict
			}
			if parsed.sourcesSet {
				cur.Sources = parsed.sources
			}
			if parsed.descSet {
				cur.Description = parsed.desc
			}
			cur = cur.Normalized()
			if err := cur.Validate(); err != nil {
				return exitcode.InvalidArg(err.Error())
			}
			m[parsed.name] = cur
			return nil
		},
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"dryRun":  parsed.dryRun,
			"name":    parsed.name,
			"profile": saved.Strategies[parsed.name],
			"version": saved.Version,
		})
	}
	if parsed.dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 策略 %s 校验通过（目标配置版本=%d，未写入磁盘）\n", parsed.name, saved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已保存自定义策略 %s（配置版本=%d）\n", parsed.name, saved.Version)
	return nil
}

func (a *appContext) parseStrategySetArgs(rest []string) (strategySetArgs, bool, error) {
	var out strategySetArgs
	var pos []string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyStrategySetFlag(rest, &i, arg, &out)
			if err != nil || wantHelp {
				return out, wantHelp, err
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) != 1 {
		return out, false, exitcode.InvalidArg("strategy set 需要且仅需 1 个策略名称参数")
	}
	out.name = strings.ToLower(strings.TrimSpace(pos[0]))
	return out, false, nil
}

func (a *appContext) applyStrategySetFlag(rest []string, idx *int, arg string, out *strategySetArgs) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--algorithm", "--alg":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		out.algorithm = strings.ToLower(strings.TrimSpace(raw))
		return false, err
	case "--providers", "-p":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		out.providersSet = true
		out.providers = store.SplitCommaKeys(raw)
		return false, err
	case "--strict":
		val, err := parseBoolFlag(name, inline, hasInline)
		out.strictSet = true
		out.strict = val
		return false, err
	case "--sources":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		out.sourcesSet = true
		out.sources = v
		return false, err
	case "--desc":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		out.descSet = true
		out.desc = raw
		return false, err
	case "--expected-version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		out.expectedVer = &v
		return false, err
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		out.dryRun = val
		return false, err
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil || wantHelp {
			return wantHelp, err
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("strategy set 不支持参数 %q", arg))
		}
		return false, nil
	}
}

type strategyMutateFlags struct {
	pos         []string
	expectedVer *int
	dryRun      bool
	force       bool
	clearFlag   bool
	wantHelp    bool
}

func (a *appContext) parseStrategyMutateFlags(rest []string, cmdLabel string, allowForce, allowClear bool) (strategyMutateFlags, error) {
	var out strategyMutateFlags
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			out.pos = append(out.pos, arg)
			continue
		}
		name, inline, hasInline := splitFlag(arg)
		switch {
		case allowForce && name == "--force":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return out, err
			}
			out.force = v
		case allowClear && name == "--clear":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return out, err
			}
			out.clearFlag = v
		case name == "--dry-run":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return out, err
			}
			out.dryRun = v
		case name == "--expected-version":
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return out, err
			}
			v, err := parseNonNegInt(raw, name)
			if err != nil {
				return out, err
			}
			out.expectedVer = &v
		default:
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return out, err
			}
			if wantHelp {
				out.wantHelp = true
				return out, nil
			}
			if !handled {
				return out, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", cmdLabel, arg))
			}
		}
	}
	return out, nil
}

func (a *appContext) cmdStrategyRemove(rest []string) error {
	f, err := a.parseStrategyMutateFlags(rest, "strategy remove", true, false)
	if err != nil {
		return err
	}
	if f.wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	if len(f.pos) != 1 {
		return exitcode.InvalidArg("strategy remove 需要且仅需 1 个策略名称")
	}
	target := strings.ToLower(strings.TrimSpace(f.pos[0]))

	st, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	cur, err := st.Load()
	if err != nil {
		return err
	}
	if _, ok := cur.Strategies[target]; !ok {
		return exitcode.NotFoundErr("STRATEGY_NOT_FOUND", fmt.Sprintf("策略 %q 不存在", target))
	}
	inUse := findStrategyRefs(cur, target)
	if len(inUse) > 0 && !f.force {
		return exitcode.ConflictErr("STRATEGY_IN_USE",
			fmt.Sprintf("策略 %q 正被引用（%s）；请先解绑或加 --force 一并解除引用后删除", target, strings.Join(inUse, ", ")))
	}

	var clearDefault *string
	if cur.DefaultStrategy == target {
		empty := ""
		clearDefault = &empty
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: f.expectedVer,
		DryRun:          f.dryRun,
		DefaultStrategy: clearDefault,
		MutateStrategies: func(m map[string]dispatch.Profile) error {
			delete(m, target)
			return nil
		},
		MutateModeStrategies: func(m map[string]string) error {
			for modeKey, sName := range m {
				if sName == target {
					delete(m, modeKey)
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if !f.dryRun {
		_, _ = dispatch.NewCursorStore(resolved).Delete("preset:" + target)
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": f.dryRun, "removed": target, "version": saved.Version})
	}
	_, _ = fmt.Fprintf(a.stdout, "已删除策略 %s 并清理对应游标（配置版本=%d）\n", target, saved.Version)
	return nil
}

func (a *appContext) cmdStrategyDefault(rest []string) error {
	f, err := a.parseStrategyMutateFlags(rest, "strategy default", false, true)
	if err != nil {
		return err
	}
	if f.wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	if f.clearFlag && len(f.pos) > 0 {
		return exitcode.InvalidArg("strategy default 不能同时传策略名与 --clear")
	}
	if !f.clearFlag && len(f.pos) != 1 {
		return exitcode.InvalidArg("strategy default 需要 1 个策略名，或使用 --clear 恢复各模式内置默认")
	}
	target := ""
	if !f.clearFlag {
		target = strings.ToLower(strings.TrimSpace(f.pos[0]))
	}
	st, _, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: f.expectedVer,
		DryRun:          f.dryRun,
		DefaultStrategy: &target,
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": f.dryRun, "defaultStrategy": saved.DefaultStrategy, "version": saved.Version})
	}
	if target == "" {
		_, _ = fmt.Fprintf(a.stdout, "已清除全局默认策略，恢复各模式内置默认（配置版本=%d）\n", saved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已将全局默认策略设为 %s（配置版本=%d）\n", target, saved.Version)
	return nil
}

func (a *appContext) cmdStrategyBind(rest []string) error {
	f, err := a.parseStrategyMutateFlags(rest, "strategy bind", false, false)
	if err != nil {
		return err
	}
	if f.wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	if len(f.pos) != 2 {
		return exitcode.InvalidArg("strategy bind 需要 2 个参数：<MODE> <STRATEGY_NAME>")
	}
	modeKey := strings.ToLower(strings.TrimSpace(f.pos[0]))
	stratName := strings.ToLower(strings.TrimSpace(f.pos[1]))
	st, _, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: f.expectedVer,
		DryRun:          f.dryRun,
		MutateModeStrategies: func(m map[string]string) error {
			m[modeKey] = stratName
			return nil
		},
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": f.dryRun, "mode": modeKey, "strategy": stratName, "version": saved.Version})
	}
	_, _ = fmt.Fprintf(a.stdout, "已将模式 %s 绑定至策略 %s（配置版本=%d）\n", modeKey, stratName, saved.Version)
	return nil
}

func (a *appContext) cmdStrategyUnbind(rest []string) error {
	f, err := a.parseStrategyMutateFlags(rest, "strategy unbind", false, false)
	if err != nil {
		return err
	}
	if f.wantHelp {
		return printSubcommandHelp(a.stdout, "strategy")
	}
	if len(f.pos) != 1 {
		return exitcode.InvalidArg("strategy unbind 需要且仅需 1 个模式名参数")
	}
	modeKey := strings.ToLower(strings.TrimSpace(f.pos[0]))
	st, _, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: f.expectedVer,
		DryRun:          f.dryRun,
		MutateModeStrategies: func(m map[string]string) error {
			delete(m, modeKey)
			return nil
		},
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": f.dryRun, "unboundMode": modeKey, "version": saved.Version})
	}
	_, _ = fmt.Fprintf(a.stdout, "已解除模式 %s 的策略绑定（配置版本=%d）\n", modeKey, saved.Version)
	return nil
}

func (a *appContext) cmdStrategyCursors(rest []string) error {
	reset := false
	var pos []string
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}
		name, inline, hasInline := splitFlag(arg)
		switch name {
		case "--reset":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return err
			}
			reset = v
		default:
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "strategy")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("strategy cursors 不支持参数 %q", arg))
			}
		}
	}
	if len(pos) > 1 {
		return exitcode.InvalidArg("strategy cursors 最多接受 1 个目标作用域参数")
	}
	_, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	cs := dispatch.NewCursorStore(resolved)
	if reset {
		target := ""
		if len(pos) == 1 {
			target = pos[0]
		}
		removed, err := cs.Clear(target)
		if err != nil {
			return err
		}
		if a.jsonMode {
			return a.writeJSON(map[string]any{"cleared": removed, "target": target})
		}
		_, _ = fmt.Fprintf(a.stdout, "已清理 %d 条轮询游标记录\n", removed)
		return nil
	}
	list, err := cs.List()
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"cursors": list})
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "当前暂无轮询游标记录")
		return nil
	}
	for _, c := range list {
		_, _ = fmt.Fprintf(a.stdout, "%-28s nextIndex=%d updatedAt=%s\n", c.Scope, c.NextIndex, c.UpdatedAt.Format("2006-01-02T15:04:05Z"))
	}
	return nil
}

func (a *appContext) parseOneStrategyPositional(rest []string, cmdLabel string) (string, bool, error) {
	var pos []string
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}
		name, inline, hasInline := splitFlag(arg)
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return "", false, err
		}
		if wantHelp {
			return "", true, nil
		}
		if !handled {
			return "", false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", cmdLabel, arg))
		}
	}
	if len(pos) != 1 {
		return "", false, exitcode.InvalidArg(fmt.Sprintf("%s 需要且仅需 1 个策略名称参数", cmdLabel))
	}
	return strings.ToLower(strings.TrimSpace(pos[0])), false, nil
}

func findStrategyRefs(cfg store.Config, name string) []string {
	var refs []string
	if cfg.DefaultStrategy == name {
		refs = append(refs, "defaultStrategy")
	}
	for _, m := range sortedKeys(cfg.ModeStrategies) {
		if cfg.ModeStrategies[m] == name {
			refs = append(refs, "mode:"+m)
		}
	}
	return refs
}

func strictLabel(strict bool) string {
	if strict {
		return "严格白名单（仅用名单内供应商）"
	}
	return "优先顺序 + 其余已启用插件自动容灾补位"
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedProfileKeys(m map[string]dispatch.Profile) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
