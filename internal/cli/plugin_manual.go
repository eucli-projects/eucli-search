package cli

import (
	"fmt"
	"strings"

	"eucli-search/internal/guide"
	"eucli-search/internal/pluginmgr"
	"eucli-search/internal/protocol"
)

type pluginHelpPayload struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Version       string                `json:"version"`
	Kind          string                `json:"kind"`
	Description   string                `json:"description"`
	Capabilities  []string              `json:"capabilities"`
	Modes         []string              `json:"modes"`
	Auth          protocol.AuthSpec     `json:"auth"`
	Limits        protocol.LimitsSpec   `json:"limits"`
	CostHintUSD   *float64              `json:"costHintUsd,omitempty"`
	StandardFlags []string              `json:"standardFlags"`
	Options       []protocol.OptionSpec `json:"options"`
	HasGuide      bool                  `json:"hasGuide"`
	GuideTopic    string                `json:"guideTopic,omitempty"`
}

func (a *appContext) cmdPluginHelp(rest []string) error {
	id, wantHelp, err := a.parseSinglePositional(rest, "plugin help")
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
	inst, err := mgr.Get(id)
	if err != nil {
		return err
	}
	payload := buildPluginHelpPayload(inst)
	if a.jsonMode {
		return a.writeJSON(payload)
	}
	renderPluginHelpText(a.stdout, payload)
	return nil
}

func (a *appContext) cmdPluginGuide(rest []string) error {
	id, wantHelp, err := a.parseSinglePositional(rest, "plugin guide")
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "plugin")
	}
	return a.renderPluginGuide(id)
}

func (a *appContext) renderPluginGuide(pluginID string) error {
	_, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return err
	}
	inst, body, err := mgr.ReadGuide(pluginID)
	if err != nil {
		return err
	}
	topic := pluginGuideTopic(inst)
	if a.jsonMode {
		return a.writeJSON(map[string]any{"topic": topic, "content": body})
	}
	_, _ = fmt.Fprint(a.stdout, body)
	return nil
}

func (a *appContext) listInstalledPluginGuides() []guide.Topic {
	_, mgr, _, _, err := a.openRuntime()
	if err != nil {
		return []guide.Topic{}
	}
	installed, err := mgr.ListInstalled()
	if err != nil {
		return []guide.Topic{}
	}
	out := make([]guide.Topic, 0, len(installed))
	for _, inst := range installed {
		if !inst.HasGuide {
			continue
		}
		out = append(out, pluginGuideTopic(inst))
	}
	return out
}

func pluginGuideTopic(inst pluginmgr.InstalledPlugin) guide.Topic {
	return guide.Topic{
		Name:    "plugin:" + inst.Manifest.ID,
		Title:   fmt.Sprintf("%s 插件实战指南（v%s）", inst.Manifest.Name, inst.Manifest.Version),
		Summary: inst.Manifest.Description,
		When:    fmt.Sprintf("准备深入调优或排查 %s 插件参数、配额与场景时", inst.Manifest.ID),
	}
}

func buildPluginHelpPayload(inst pluginmgr.InstalledPlugin) pluginHelpPayload {
	opts := inst.Manifest.Options
	if opts == nil {
		opts = []protocol.OptionSpec{}
	}
	stdFlags := protocol.SupportedStandardFlags(inst.Manifest, inst.Spec)
	if stdFlags == nil {
		stdFlags = []string{}
	}
	guideTopic := ""
	if inst.HasGuide {
		guideTopic = "plugin:" + inst.Manifest.ID
	}
	return pluginHelpPayload{
		ID:            inst.Manifest.ID,
		Name:          inst.Manifest.Name,
		Version:       inst.Manifest.Version,
		Kind:          inst.Manifest.Kind,
		Description:   inst.Manifest.Description,
		Capabilities:  inst.Manifest.Capabilities,
		Modes:         inst.Manifest.Modes,
		Auth:          inst.Manifest.Auth,
		Limits:        inst.Manifest.Limits,
		CostHintUSD:   inst.Manifest.CostHintUSD,
		StandardFlags: stdFlags,
		Options:       opts,
		HasGuide:      inst.HasGuide,
		GuideTopic:    guideTopic,
	}
}

func renderPluginHelpText(w interface{ Write([]byte) (int, error) }, p pluginHelpPayload) {
	_, _ = fmt.Fprintf(w, "插件帮助: %s (%s @ v%s | %s)\n", p.Name, p.ID, p.Version, p.Kind)
	_, _ = fmt.Fprintf(w, "简介: %s\n", p.Description)
	_, _ = fmt.Fprintf(w, "能力: %s | 模式: %s\n", strings.Join(p.Capabilities, ", "), strings.Join(p.Modes, ", "))
	_, _ = fmt.Fprintf(w, "鉴权: %s | 条数上限: 默认 %d / 最高 %d", formatAuthSummary(p.Auth), p.Limits.DefaultMaxResults, p.Limits.MaxResults)
	if p.CostHintUSD != nil {
		_, _ = fmt.Fprintf(w, " | 参考单价: $%g/次", *p.CostHintUSD)
	}
	_, _ = fmt.Fprintln(w)

	_, _ = fmt.Fprintln(w, "\n支持的通用 CLI 参数:")
	if len(p.StandardFlags) == 0 {
		_, _ = fmt.Fprintln(w, "  （无额外通用过滤参数）")
	} else {
		_, _ = fmt.Fprintf(w, "  %s\n", strings.Join(p.StandardFlags, ", "))
	}

	_, _ = fmt.Fprintf(w, "\n插件专属选项（推荐传参: --option %s.<名称>=<值>）:\n", p.ID)
	if len(p.Options) == 0 {
		_, _ = fmt.Fprintln(w, "  （该插件无额外专属选项）")
	} else {
		for _, opt := range p.Options {
			renderOptionRow(w, opt)
		}
	}

	if p.HasGuide {
		_, _ = fmt.Fprintf(w, "\n实战指南: esearch guide %s  （或 esearch plugin guide %s）\n", p.GuideTopic, p.ID)
	} else {
		_, _ = fmt.Fprintln(w, "\n实战指南: （该插件未附带离线实战指南）")
	}
}

func renderOptionRow(w interface{ Write([]byte) (int, error) }, opt protocol.OptionSpec) {
	defVal := opt.Default
	if defVal == "" {
		defVal = "-"
	}
	meta := fmt.Sprintf("type=%s scope=%s default=%s", opt.Type, opt.EffectiveScope(), defVal)
	if len(opt.Enum) > 0 {
		meta += fmt.Sprintf(" values=[%s]", strings.Join(opt.Enum, "|"))
	}
	_, _ = fmt.Fprintf(w, "  %-18s %s\n", opt.Name, opt.Description)
	_, _ = fmt.Fprintf(w, "  %-18s (%s)\n", "", meta)
}

func formatAuthSummary(auth protocol.AuthSpec) string {
	mode := "可选"
	if auth.Required && !auth.AllowAnonymous {
		mode = "必填"
	} else if !auth.Required && auth.AllowAnonymous {
		mode = "免 Key / 可选"
	}
	if len(auth.EnvVars) > 0 {
		return fmt.Sprintf("%s（环境变量 %s）", mode, strings.Join(auth.EnvVars, "/"))
	}
	return mode
}
