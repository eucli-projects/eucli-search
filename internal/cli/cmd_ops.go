package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"eucli-search/internal/cooldown"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/pluginmgr"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
	"eucli-search/internal/store"
)

const defaultDoctorProbeBudget = 10 * time.Second

type doctorRow struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
	Keys    int    `json:"keysCount"`
	Cooling bool   `json:"cooling"`
	ProbeOK bool   `json:"probeOk"`
	LiveOK  *bool  `json:"liveOk,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

func (a *appContext) cmdCooldown(rest []string) error {
	sub := "list"
	args := rest
	if len(rest) > 0 {
		first := rest[0]
		if first == "-h" || first == "--help" {
			return printSubcommandHelp(a.stdout, "cooldown")
		}
		if !strings.HasPrefix(first, "-") {
			sub = strings.ToLower(first)
			args = rest[1:]
		}
	}
	switch sub {
	case "list":
		return a.cmdCooldownList(args)
	case "clear":
		return a.cmdCooldownClear(args)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("cooldown 未知子命令 %q（支持 list / clear）", sub))
	}
}

func (a *appContext) cmdCooldownList(rest []string) error {
	for i := 0; i < len(rest); i++ {
		name, inline, hasInline := splitFlag(rest[i])
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "cooldown")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("cooldown list 不支持参数 %q", rest[i]))
		}
	}
	_, _, cd, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	entries, err := cd.List()
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"cooldowns": entries})
	}
	if len(entries) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "当前没有任何处于冷却期的供应商")
		return nil
	}
	for _, e := range entries {
		_, _ = fmt.Fprintf(a.stdout, "%-20s strikes=%d until=%s reason=%s\n", e.Key, e.Strikes, e.Until.Format(time.RFC3339), e.Reason)
	}
	return nil
}

func (a *appContext) cmdCooldownClear(rest []string) error {
	var pos []string
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "cooldown")
			}
			if !handled {
				return exitcode.InvalidArg(fmt.Sprintf("cooldown clear 不支持参数 %q", arg))
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) > 1 {
		return exitcode.InvalidArg("cooldown clear 最多接受 1 个插件 ID")
	}
	target := ""
	if len(pos) == 1 {
		target = pos[0]
	}
	_, _, cd, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	removed, err := cd.Clear(target)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"cleared": removed, "target": target})
	}
	_, _ = fmt.Fprintf(a.stdout, "已清理 %d 条冷却记录\n", removed)
	return nil
}

func (a *appContext) cmdDoctor(rest []string) error {
	live, timeout, filter, wantHelp, err := a.parseDoctorArgs(rest)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "doctor")
	}

	st, mgr, cd, resolved, err := a.openRuntime()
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
	manifests := make([]protocol.Manifest, 0, len(installed))
	for _, p := range installed {
		manifests = append(manifests, p.Manifest)
	}
	redactor := redact.New(cfg.AllSecretValues(manifests)...)

	rows := make([]doctorRow, 0, len(installed))
	for _, inst := range installed {
		if len(filter) > 0 && !filter[inst.Manifest.ID] {
			continue
		}
		rows = append(rows, checkSinglePlugin(mgr, cfg, cd, redactor, inst, live, timeout))
	}

	if a.jsonMode {
		return a.writeJSON(map[string]any{"dataDir": resolved, "live": live, "plugins": rows})
	}
	_, _ = fmt.Fprintf(a.stdout, "体检数据目录: %s（已安装 %d 款插件）\n", resolved.Path, len(rows))
	for _, r := range rows {
		_, _ = fmt.Fprintf(a.stdout, "  %-12s v%-7s %-11s enabled=%v keys=%d probe=%v cooling=%v %s\n",
			r.ID, r.Version, r.Kind, r.Enabled, r.Keys, r.ProbeOK, r.Cooling, r.Detail)
	}
	return nil
}

func (a *appContext) parseDoctorArgs(rest []string) (bool, time.Duration, map[string]bool, bool, error) {
	live := false
	timeout := defaultDoctorProbeBudget
	filter := map[string]bool{}
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		name, inline, hasInline := splitFlag(arg)
		switch name {
		case "--live":
			val, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return false, 0, nil, false, err
			}
			live = val
		case "-p", "--providers":
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return false, 0, nil, false, err
			}
			for _, id := range store.SplitCommaKeys(raw) {
				filter[strings.ToLower(strings.TrimSpace(id))] = true
			}
		case "--timeout":
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return false, 0, nil, false, err
			}
			ms, err := parseNonNegInt(raw, name)
			if err != nil {
				return false, 0, nil, false, err
			}
			timeout = time.Duration(ms) * time.Millisecond
		default:
			handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
			if err != nil || wantHelp {
				return false, 0, nil, wantHelp, err
			}
			if !handled {
				return false, 0, nil, false, exitcode.InvalidArg(fmt.Sprintf("doctor 不支持参数 %q", arg))
			}
		}
	}
	return live, timeout, filter, false, nil
}

func checkSinglePlugin(mgr *pluginmgr.Manager, cfg store.Config, cd *cooldown.Store, redactor *redact.Redactor, inst pluginmgr.InstalledPlugin, live bool, timeout time.Duration) doctorRow {
	pcfg := cfg.ProviderConfig(inst.Manifest.ID)
	keys := cfg.ResolveAPIKeys(inst.Manifest)
	cooling, _, _ := cd.IsCooling(inst.Manifest.ID, len(keys) > 0)
	row := doctorRow{
		ID:      inst.Manifest.ID,
		Version: inst.Manifest.Version,
		Kind:    inst.Manifest.Kind,
		Enabled: pcfg.IsEnabled(),
		Keys:    len(keys),
		Cooling: cooling,
	}
	exec, err := mgr.ExecutorFor(inst)
	if err != nil {
		row.Detail = redactor.Text(err.Error())
		return row
	}
	if err := exec.Probe(context.Background(), timeout); err != nil {
		row.Detail = redactor.Text(err.Error())
		return row
	}
	row.ProbeOK = true
	if !live || !row.Enabled || (len(keys) == 0 && inst.Manifest.Auth.Required && !inst.Manifest.Auth.AllowAnonymous) {
		return row
	}
	apiKey := ""
	if len(keys) > 0 {
		apiKey = keys[0]
	}
	_, liveErr := exec.Execute(context.Background(), protocol.ExecuteRequest{
		Operation:  protocol.CapSearch,
		Query:      "ping",
		Mode:       string(registry.ModeGeneral),
		MaxResults: 1,
		TimeoutMs:  timeout.Milliseconds(),
		APIKey:     apiKey,
		BaseURL:    pcfg.BaseURL,
	})
	ok := liveErr == nil
	row.LiveOK = &ok
	if liveErr != nil {
		row.Detail = redactor.Text(liveErr.Error())
	}
	return row
}

func (a *appContext) cmdModes(rest []string) error {
	for i := 0; i < len(rest); i++ {
		name, inline, hasInline := splitFlag(rest[i])
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "modes")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("modes 不支持参数 %q", rest[i]))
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

	type modeRow struct {
		Mode            registry.Mode          `json:"mode"`
		Input           registry.InputKind     `json:"input"`
		DefaultMerge    registry.MergeStrategy `json:"defaultMerge"`
		DefaultSources  int                    `json:"defaultSources"`
		AttemptBudgetMs int64                  `json:"attemptBudgetMs"`
		DeadlineMs      int64                  `json:"deadlineMs"`
		StragglerCapMs  int64                  `json:"stragglerCapMs"`
		AutoEligible    bool                   `json:"autoEligible"`
		Description     string                 `json:"description"`
		WhenToUse       string                 `json:"whenToUse"`
		Providers       []string               `json:"providers"`
	}
	all := registry.AllModes()
	rows := make([]modeRow, 0, len(all))
	for _, spec := range all {
		matched := []string{}
		if spec.Mode == registry.ModeExtract {
			matched = append(matched, "local-fetch(builtin)")
		}
		for _, inst := range installed {
			if !cfg.ProviderConfig(inst.Manifest.ID).IsEnabled() {
				continue
			}
			if spec.Mode == registry.ModeExtract && inst.Manifest.HasCapability(protocol.CapExtract) {
				matched = append(matched, inst.Manifest.ID)
			} else if spec.Mode != registry.ModeExtract && inst.Manifest.SupportsMode(string(spec.Mode)) {
				matched = append(matched, inst.Manifest.ID)
			}
		}
		rows = append(rows, modeRow{
			Mode:            spec.Mode,
			Input:           spec.Input,
			DefaultMerge:    spec.DefaultMerge,
			DefaultSources:  spec.DefaultSources,
			AttemptBudgetMs: spec.AttemptBudget.Milliseconds(),
			DeadlineMs:      spec.Deadline.Milliseconds(),
			StragglerCapMs:  spec.StragglerCap.Milliseconds(),
			AutoEligible:    spec.AutoEligible,
			Description:     spec.Description,
			WhenToUse:       spec.WhenToUse,
			Providers:       matched,
		})
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{"modes": rows})
	}
	for _, r := range rows {
		_, _ = fmt.Fprintf(a.stdout, "%-10s %-6s %-6s providers=[%s]  %s\n",
			r.Mode, r.DefaultMerge, r.Input, strings.Join(r.Providers, ","), r.Description)
	}
	return nil
}
