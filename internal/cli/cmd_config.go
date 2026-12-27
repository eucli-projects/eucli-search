package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"eucli-search/internal/dispatch"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/ioinput"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/store"
)

func (a *appContext) cmdConfig(args []string) error {
	sub := "show"
	rest := args
	if len(args) > 0 {
		first := args[0]
		if first == "-h" || first == "--help" {
			return printSubcommandHelp(a.stdout, "config")
		}
		if !strings.HasPrefix(first, "-") {
			sub = strings.ToLower(first)
			rest = args[1:]
		}
	}
	switch sub {
	case "show":
		return a.cmdConfigShow(rest)
	case "set":
		return a.cmdConfigSet(rest)
	case "reset":
		return a.cmdConfigReset(rest)
	case "provider-set":
		return a.cmdConfigProviderSet(rest)
	case "provider-unset":
		return a.cmdConfigProviderUnset(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("config 未知子命令 %q（支持 show / set / reset / provider-set / provider-unset）", sub))
	}
}

func (a *appContext) cmdConfigShow(rest []string) error {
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
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "config")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("config show 不支持参数 %q", arg))
	}

	st, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	cfg, err := st.Load()
	if err != nil {
		return err
	}
	sanitized := sanitizeConfigForDisplay(cfg)
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dataDir": resolved, "config": sanitized})
	}
	_, _ = fmt.Fprintf(a.stdout, "数据目录: %s（来源：%s）\n", resolved.Path, resolved.Source)
	_, _ = fmt.Fprintf(a.stdout, "配置版本: %d\n", sanitized.Version)
	_, _ = fmt.Fprintf(a.stdout, "日志级别: %s\n", sanitized.LogLevel)
	_, _ = fmt.Fprintf(a.stdout, "备注内容: %q\n", sanitized.Note)
	_, _ = fmt.Fprintf(a.stdout, "插件商店源: %s\n", sanitized.EffectiveRegistrySource())
	_, _ = fmt.Fprintf(a.stdout, "默认模式: %s | 默认策略: %s | 并发源数: %d | 默认条数: %d | 最大输出字符: %d\n",
		sanitized.DefaultMode, displayDefaultStrategy(sanitized.DefaultStrategy), sanitized.DefaultSources, sanitized.DefaultMaxResults, sanitized.DefaultMaxOutputChars)
	if len(sanitized.Strategies) > 0 {
		_, _ = fmt.Fprintf(a.stdout, "自定义策略: %d 套（运行 esearch strategy list 查看明细）\n", len(sanitized.Strategies))
	}
	if len(sanitized.ModeStrategies) > 0 {
		modes := sortedKeys(sanitized.ModeStrategies)
		pairs := make([]string, 0, len(modes))
		for _, m := range modes {
			pairs = append(pairs, m+"->"+sanitized.ModeStrategies[m])
		}
		_, _ = fmt.Fprintf(a.stdout, "模式策略绑定: %s\n", strings.Join(pairs, ", "))
	}
	if len(sanitized.Providers) > 0 {
		ids := make([]string, 0, len(sanitized.Providers))
		for id := range sanitized.Providers {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		_, _ = fmt.Fprintln(a.stdout, "已配置供应商:")
		for _, id := range ids {
			p := sanitized.Providers[id]
			_, _ = fmt.Fprintf(a.stdout, "  - %s: enabled=%v keys=%v baseUrl=%q\n", id, p.IsEnabled(), p.APIKeys, p.BaseURL)
		}
	}
	return nil
}

func (a *appContext) cmdConfigSet(rest []string) error {
	req, changed, wantHelp, err := a.parseConfigSetArgs(rest)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "config")
	}
	if !changed {
		return exitcode.InvalidArg("config set 未指定任何配置项")
	}
	st, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(req)
	if err != nil {
		return err
	}
	sanitized := sanitizeConfigForDisplay(saved)
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": req.DryRun, "dataDir": resolved, "config": sanitized})
	}
	if req.DryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 配置校验通过（目标版本=%d，日志级别=%s，未写入磁盘）\n", saved.Version, saved.LogLevel)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已更新便携配置（版本=%d，日志级别=%s，目录=%s）\n", saved.Version, saved.LogLevel, resolved.Path)
	return nil
}

func (a *appContext) cmdConfigReset(rest []string) error {
	var expectedVer *int
	dryRun := false
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return exitcode.InvalidArg(fmt.Sprintf("config reset 不支持位置参数 %q", arg))
		}
		name, inline, hasInline := splitFlag(arg)
		switch name {
		case "--dry-run":
			val, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return err
			}
			dryRun = val
		case "--expected-version":
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			v, err := parseNonNegInt(raw, name)
			if err != nil {
				return err
			}
			expectedVer = &v
		default:
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "config")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("config reset 不支持参数 %q", arg))
			}
		}
	}

	st, resolved, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Reset(expectedVer, dryRun)
	if err != nil {
		return err
	}
	if !dryRun {
		_, _ = dispatch.NewCursorStore(resolved).Clear("")
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": dryRun, "dataDir": resolved, "config": sanitizeConfigForDisplay(saved)})
	}
	if dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 重置配置校验通过（目标版本=%d，未写入磁盘）\n", saved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已重置便携配置为默认值（版本=%d，目录=%s）\n", saved.Version, resolved.Path)
	return nil
}

type providerSetArgs struct {
	pluginID       string
	expectedVer    *int
	dryRun         bool
	apiKeyDirect   bool
	apiKeyVal      string
	apiKeyFileSet  bool
	apiKeyFilePath string
	baseURLSet     bool
	baseURL        string
	enabled        *bool
	extraOptions   map[string]any
}

func (a *appContext) cmdConfigProviderSet(rest []string) error {
	parsed, wantHelp, err := a.parseProviderSetArgs(rest)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "config")
	}
	if err := protocol.ValidatePluginID(parsed.pluginID); err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	inputSess := ioinput.NewSession(a.stdin)
	keyText, keyProvided, err := inputSess.ReadTextOption(parsed.apiKeyDirect, parsed.apiKeyVal, parsed.apiKeyFileSet, parsed.apiKeyFilePath, "api-key")
	if err != nil {
		return err
	}
	if !keyProvided && !parsed.baseURLSet && parsed.enabled == nil && len(parsed.extraOptions) == 0 {
		return exitcode.InvalidArg("provider-set 至少需指定 --api-key / --api-key-file / --base-url / --enabled / --option 之一")
	}

	st, mgr, _, resolved, err := a.openRuntime()
	if err != nil {
		return err
	}
	if len(parsed.extraOptions) > 0 {
		if inst, gerr := mgr.Get(parsed.pluginID); gerr == nil {
			validated, verr := protocol.ValidateConfigOptions(inst.Manifest, parsed.extraOptions)
			if verr != nil {
				return exitcode.InvalidArg(verr.Error())
			}
			parsed.extraOptions = validated
		}
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: parsed.expectedVer,
		DryRun:          parsed.dryRun,
		MutateProviders: func(m map[string]store.ProviderSettings) error {
			cur := m[parsed.pluginID]
			if keyProvided {
				cur.APIKeys = store.SplitCommaKeys(keyText)
			}
			if parsed.baseURLSet {
				cur.BaseURL = strings.TrimSpace(parsed.baseURL)
			}
			if parsed.enabled != nil {
				b := *parsed.enabled
				cur.Enabled = &b
			}
			if len(parsed.extraOptions) > 0 {
				if cur.Extra == nil {
					cur.Extra = map[string]any{}
				}
				for k, v := range parsed.extraOptions {
					cur.Extra[k] = v
				}
			}
			m[parsed.pluginID] = cur
			return nil
		},
	})
	if err != nil {
		return err
	}
	sanitized := sanitizeConfigForDisplay(saved)
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": parsed.dryRun, "pluginId": parsed.pluginID, "dataDir": resolved, "provider": sanitized.Providers[parsed.pluginID], "version": saved.Version})
	}
	if parsed.dryRun {
		_, _ = fmt.Fprintf(a.stdout, "[预演] 供应商 %s 配置校验通过（目标版本=%d，未写入磁盘）\n", parsed.pluginID, saved.Version)
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "已更新供应商 %s 配置（配置版本=%d）\n", parsed.pluginID, saved.Version)
	return nil
}

func (a *appContext) parseProviderSetArgs(rest []string) (providerSetArgs, bool, error) {
	var out providerSetArgs
	out.extraOptions = map[string]any{}
	var pos []string
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyProviderSetFlag(rest, &i, arg, &out)
			if err != nil || wantHelp {
				return out, wantHelp, err
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) != 1 {
		return out, false, exitcode.InvalidArg("config provider-set 需要且仅需 1 个插件 ID 参数")
	}
	out.pluginID = strings.ToLower(strings.TrimSpace(pos[0]))
	return out, false, nil
}

func (a *appContext) applyProviderSetFlag(rest []string, idx *int, arg string, out *providerSetArgs) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--api-key":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.apiKeyDirect = true
		out.apiKeyVal = raw
		return false, nil
	case "--api-key-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.apiKeyFileSet = true
		out.apiKeyFilePath = raw
		return false, nil
	case "--base-url":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.baseURLSet = true
		out.baseURL = raw
		return false, nil
	case "--enabled":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.enabled = &val
		return false, nil
	case "--option":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		k, v, ok := strings.Cut(raw, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return false, exitcode.InvalidArg(fmt.Sprintf("--option 必须采用 key=value 格式，收到 %q", raw))
		}
		out.extraOptions[strings.TrimSpace(k)] = strings.TrimSpace(v)
		return false, nil
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.dryRun = val
		return false, nil
	case "--expected-version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		out.expectedVer = &v
		return false, nil
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("config provider-set 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func (a *appContext) cmdConfigProviderUnset(rest []string) error {
	pluginID, expectedVer, dryRun, wantHelp, err := a.parseProviderUnsetArgs(rest)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "config")
	}
	if err := protocol.ValidatePluginID(pluginID); err != nil {
		return exitcode.InvalidArg(err.Error())
	}

	st, _, err := a.openStore()
	if err != nil {
		return err
	}
	saved, err := st.Update(store.UpdateRequest{
		ExpectedVersion: expectedVer,
		DryRun:          dryRun,
		MutateProviders: func(m map[string]store.ProviderSettings) error {
			delete(m, pluginID)
			return nil
		},
	})
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"dryRun": dryRun, "removedProvider": pluginID, "version": saved.Version})
	}
	_, _ = fmt.Fprintf(a.stdout, "已清除供应商 %s 的配置项（配置版本=%d）\n", pluginID, saved.Version)
	return nil
}

func (a *appContext) parseProviderUnsetArgs(rest []string) (string, *int, bool, bool, error) {
	var pos []string
	var expectedVer *int
	dryRun := false
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}
		wantHelp, err := a.applyProviderUnsetFlag(rest, &i, arg, &expectedVer, &dryRun)
		if err != nil || wantHelp {
			return "", nil, false, wantHelp, err
		}
	}
	if len(pos) != 1 {
		return "", nil, false, false, exitcode.InvalidArg("config provider-unset 需要且仅需 1 个插件 ID 参数")
	}
	return strings.ToLower(strings.TrimSpace(pos[0])), expectedVer, dryRun, false, nil
}

func (a *appContext) applyProviderUnsetFlag(rest []string, idx *int, arg string, expectedVer **int, dryRun *bool) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		*dryRun = val
		return false, nil
	case "--expected-version":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		*expectedVer = &v
		return false, nil
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil || wantHelp {
			return wantHelp, err
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("config provider-unset 不支持参数 %q", arg))
		}
		return false, nil
	}
}

type configSetParseState struct {
	req           store.UpdateRequest
	changed       bool
	noteDirectSet bool
	noteDirectVal string
	noteFileSet   bool
	noteFilePath  string
}

func (a *appContext) parseConfigSetArgs(rest []string) (store.UpdateRequest, bool, bool, error) {
	var st configSetParseState
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return st.req, false, false, exitcode.InvalidArg(fmt.Sprintf("config set 不支持位置参数 %q", arg))
		}
		wantHelp, err := a.applyConfigSetFlag(rest, &i, arg, &st)
		if err != nil {
			return st.req, false, false, err
		}
		if wantHelp {
			return st.req, false, true, nil
		}
	}

	inputSess := ioinput.NewSession(a.stdin)
	noteText, noteProvided, err := inputSess.ReadTextOption(st.noteDirectSet, st.noteDirectVal, st.noteFileSet, st.noteFilePath, "note")
	if err != nil {
		return st.req, false, false, err
	}
	if noteProvided {
		st.req.Note = &noteText
		st.changed = true
	}
	return st.req, st.changed, false, nil
}

func (a *appContext) applyConfigSetFlag(rest []string, idx *int, arg string, st *configSetParseState) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--dry-run":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.req.DryRun = val
		return false, nil
	case "--log-level":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.req.LogLevel = &raw
		st.changed = true
		return false, nil
	case "--note":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.noteDirectSet = true
		st.noteDirectVal = raw
		return false, nil
	case "--note-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.noteFileSet = true
		st.noteFilePath = raw
		return false, nil
	case "--registry-source":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.req.RegistrySource = &raw
		st.changed = true
		return false, nil
	case "--default-mode":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.req.DefaultMode = &raw
		st.changed = true
		return false, nil
	case "--default-strategy":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.req.DefaultStrategy = &raw
		st.changed = true
		return false, nil
	case "--default-sources", "--default-max-results", "--default-max-output", "--expected-version":
		return applyConfigSetIntFlag(rest, idx, name, inline, hasInline, st)
	default:
		handled, wantHelp, err := a.consumeCommonFlag(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("config set 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func applyConfigSetIntFlag(rest []string, idx *int, name, inline string, hasInline bool, st *configSetParseState) (bool, error) {
	raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
	if err != nil {
		return false, err
	}
	v, err := parseNonNegInt(raw, name)
	if err != nil {
		return false, err
	}
	switch name {
	case "--default-sources":
		st.req.DefaultSources = &v
		st.changed = true
	case "--default-max-results":
		st.req.DefaultMaxResults = &v
		st.changed = true
	case "--default-max-output":
		st.req.DefaultMaxOutputChars = &v
		st.changed = true
	case "--expected-version":
		st.req.ExpectedVersion = &v
	}
	return false, nil
}

func sanitizeConfigForDisplay(cfg store.Config) store.Config {
	out := cfg
	if len(cfg.Providers) == 0 {
		return out
	}
	masked := make(map[string]store.ProviderSettings, len(cfg.Providers))
	for id, p := range cfg.Providers {
		cp := p
		if len(p.APIKeys) > 0 {
			cp.APIKeys = make([]string, len(p.APIKeys))
			for i, k := range p.APIKeys {
				cp.APIKeys[i] = redact.MaskKey(k)
			}
		}
		masked[id] = cp
	}
	out.Providers = masked
	return out
}

func displayDefaultStrategy(v string) string {
	if strings.TrimSpace(v) == "" {
		return "(按模式默认)"
	}
	return v
}

func parseNonNegInt(raw, flagName string) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < 0 {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是非负整数，收到 %q", flagName, raw))
	}
	return v, nil
}
