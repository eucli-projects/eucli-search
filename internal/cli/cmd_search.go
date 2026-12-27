package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"eucli-search/internal/dispatch"
	"eucli-search/internal/engine"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/ioinput"
	"eucli-search/internal/localfetch"
	"eucli-search/internal/pluginexec"
	"eucli-search/internal/pluginmgr"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
	"eucli-search/internal/store"
)

type runtimeProviderAdapter struct {
	exec    pluginexec.Executor
	keys    []string
	baseURL string
	extra   map[string]any
}

func (r *runtimeProviderAdapter) Manifest() protocol.Manifest { return r.exec.Manifest() }
func (r *runtimeProviderAdapter) Keys() []string              { return r.keys }
func (r *runtimeProviderAdapter) BaseURL() string             { return r.baseURL }
func (r *runtimeProviderAdapter) Execute(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
	if len(r.extra) > 0 {
		merged := make(map[string]any, len(req.PluginConfig)+len(r.extra))
		for k, v := range req.PluginConfig {
			merged[k] = v
		}
		for k, v := range r.extra {
			merged[k] = v
		}
		req.PluginConfig = merged
	}
	return r.exec.Execute(ctx, req)
}

type searchCLIArgs struct {
	queryDirectSet bool
	queryDirectVal string
	queryFileSet   bool
	queryFilePath  string
	compact        bool
	strategyName   string
	req            engine.RunRequest
}

func (a *appContext) cmdSearch(rest []string) error {
	return a.runQueryCommand(rest, false)
}

func (a *appContext) cmdExtract(rest []string) error {
	return a.runQueryCommand(rest, true)
}

func (a *appContext) runQueryCommand(rest []string, isExtract bool) error {
	parsed, wantHelp, err := a.parseSearchArgs(rest, isExtract)
	if err != nil {
		return err
	}
	if wantHelp {
		if isExtract {
			return printSubcommandHelp(a.stdout, "extract")
		}
		return printSubcommandHelp(a.stdout, "search")
	}

	optName := "query"
	if isExtract {
		optName = "url"
	}
	inputSess := ioinput.NewSession(a.stdin)
	text, provided, err := inputSess.ReadTextOption(parsed.queryDirectSet, parsed.queryDirectVal, parsed.queryFileSet, parsed.queryFilePath, optName)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if !provided || text == "" {
		return exitcode.InvalidArg(fmt.Sprintf("%s 缺少输入（请传入位置参数、--%s 或 --%s-file）", optName, optName, optName))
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

	providers, manifests := buildEnabledProviders(mgr, cfg, installed)
	if err := protocol.ValidateScopedOptionsForProviders(manifests, parsed.req.Options); err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	redactor := redact.New(cfg.AllSecretValues(manifests)...)
	localFn := func(ctx context.Context, targetURL string, timeout time.Duration, maxChars int, allowPrivate bool) (protocol.ExtractDocument, error) {
		return localfetch.Fetch(ctx, localfetch.Request{
			URL:                 targetURL,
			Timeout:             timeout,
			MaxChars:            maxChars,
			AllowPrivateNetwork: allowPrivate,
		})
	}

	req := parsed.req
	if isExtract {
		req.Mode = registry.ModeExtract
		req.URL = text
	} else {
		req.Query = text
		if req.Mode == "" {
			if m, merr := registry.ParseMode(cfg.DefaultMode); merr == nil {
				req.Mode = m
			}
		}
	}
	routeInput := req.Query
	if routeInput == "" {
		routeInput = req.URL
	}
	decision := registry.Route(req.Mode, routeInput, req.TimeRange)
	plan, err := dispatch.ResolvePlan(dispatch.ResolveInput{
		RequestedStrategy: parsed.strategyName,
		ResolvedMode:      decision.ResolvedMode,
		DefaultStrategy:   cfg.DefaultStrategy,
		ModeStrategies:    cfg.ModeStrategies,
		Profiles:          cfg.Strategies,
	})
	if err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	req.Strategy = plan.Algorithm
	req.StrategyPreset = plan.PresetName
	if len(req.PinnedProviders) == 0 {
		req.PreferredProviders = plan.PreferredProviders
		req.StrictProviders = plan.Strict
	}
	if req.Sources <= 0 {
		if plan.Sources > 0 {
			req.Sources = plan.Sources
		} else if plan.Algorithm != registry.StrategyRace {
			req.Sources = cfg.DefaultSources
		}
	}
	if req.MaxResults <= 0 {
		req.MaxResults = cfg.DefaultMaxResults
	}
	if req.MaxOutputChars <= 0 {
		req.MaxOutputChars = cfg.DefaultMaxOutputChars
	}

	cursors := dispatch.NewCursorStore(resolved)
	runner := engine.NewRunnerWithCursors(providers, cd, cursors, redactor, localFn)
	resp := runner.Run(context.Background(), req)

	if a.jsonMode {
		payload := any(resp)
		if parsed.compact {
			payload = compactRunResponse(resp)
		}
		if resp.Status == engine.StatusUnavailable {
			return exitcode.SourceErr("ALL_PROVIDERS_UNAVAILABLE", "未能从任何可用供应商获得结果", nil).
				WithDetail("result", payload)
		}
		return a.writeJSON(payload)
	}

	renderRunResponseText(a.stdout, resp, parsed.compact)
	if resp.Status == engine.StatusUnavailable {
		return exitcode.SourceErr("ALL_PROVIDERS_UNAVAILABLE", "未能从任何可用供应商获得结果", nil)
	}
	return nil
}

func buildEnabledProviders(mgr *pluginmgr.Manager, cfg store.Config, installed []pluginmgr.InstalledPlugin) ([]engine.Provider, []protocol.Manifest) {
	providers := make([]engine.Provider, 0, len(installed))
	manifests := make([]protocol.Manifest, 0, len(installed))
	for _, inst := range installed {
		manifests = append(manifests, inst.Manifest)
		pcfg := cfg.ProviderConfig(inst.Manifest.ID)
		if !pcfg.IsEnabled() {
			continue
		}
		exec, err := mgr.ExecutorFor(inst)
		if err != nil {
			continue
		}
		providers = append(providers, &runtimeProviderAdapter{
			exec:    exec,
			keys:    cfg.ResolveAPIKeys(inst.Manifest),
			baseURL: pcfg.BaseURL,
			extra:   pcfg.Extra,
		})
	}
	return providers, manifests
}

func (a *appContext) parseSearchArgs(rest []string, isExtract bool) (searchCLIArgs, bool, error) {
	var out searchCLIArgs
	out.req.Options = map[string]any{}
	var pos []string
	afterDoubleDash := false

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applySearchFlag(rest, &i, arg, isExtract, &out)
			if err != nil || wantHelp {
				return out, wantHelp, err
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) > 0 {
		if out.queryDirectSet || out.queryFileSet {
			return out, false, exitcode.InvalidArg("不能同时通过位置参数与 --query/--query-file（或 --url/--url-file）提供输入")
		}
		out.queryDirectSet = true
		out.queryDirectVal = strings.Join(pos, " ")
	}
	return out, false, nil
}

func (a *appContext) applySearchFlag(rest []string, idx *int, arg string, isExtract bool, out *searchCLIArgs) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "-q", "--query", "-u", "--url":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.queryDirectSet = true
		out.queryDirectVal = raw
		return false, nil
	case "--query-file", "--url-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.queryFileSet = true
		out.queryFilePath = raw
		return false, nil
	case "-m", "--mode":
		if isExtract {
			return false, exitcode.InvalidArg("extract 子命令固定使用 extract 模式，不支持 --mode")
		}
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		m, err := registry.ParseMode(raw)
		if err != nil {
			return false, exitcode.InvalidArg(err.Error())
		}
		out.req.Mode = m
		return false, nil
	case "-p", "--providers", "--provider":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.req.PinnedProviders = append(out.req.PinnedProviders, store.SplitCommaKeys(raw)...)
		return false, nil
	case "--strategy":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		out.strategyName = strings.ToLower(strings.TrimSpace(raw))
		return false, nil
	default:
		return a.applySearchSecondaryFlag(rest, idx, arg, name, inline, hasInline, out)
	}
}

func (a *appContext) applySearchSecondaryFlag(rest []string, idx *int, arg, name, inline string, hasInline bool, out *searchCLIArgs) (bool, error) {
	switch name {
	case "--sources", "-n", "--max-results", "--max-output", "--timeout", "--deadline":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		switch name {
		case "--sources":
			out.req.Sources = v
		case "-n", "--max-results":
			out.req.MaxResults = v
		case "--max-output":
			out.req.MaxOutputChars = v
		case "--timeout":
			out.req.AttemptLimit = time.Duration(v) * time.Millisecond
		case "--deadline":
			out.req.Deadline = time.Duration(v) * time.Millisecond
		}
		return false, nil
	case "--time-range", "--start-date", "--end-date", "--lang", "--zone", "--country", "--domain", "--tag", "--search-depth", "--topic":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		assignSearchStringOpt(name, raw, &out.req)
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
		out.req.Options[strings.TrimSpace(k)] = strings.TrimSpace(v)
		return false, nil
	case "--include-content", "--include-answer", "--no-top-up", "--compact", "--allow-private-network":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		switch name {
		case "--include-content":
			out.req.IncludeContent = val
		case "--include-answer":
			out.req.IncludeAnswer = val
		case "--no-top-up":
			out.req.NoTopUp = val
		case "--compact":
			out.compact = val
		case "--allow-private-network":
			out.req.AllowPrivateNetwork = val
		}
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
			return false, exitcode.InvalidArg(fmt.Sprintf("不支持参数 %q", arg))
		}
		return false, nil
	}
}

func assignSearchStringOpt(name, raw string, req *engine.RunRequest) {
	switch name {
	case "--time-range":
		req.TimeRange = raw
	case "--start-date":
		req.StartDate = raw
	case "--end-date":
		req.EndDate = raw
	case "--lang":
		req.Language = raw
	case "--zone":
		req.Zone = raw
	case "--country":
		req.Country = raw
	case "--domain":
		req.Domain = raw
	case "--tag":
		req.Tag = raw
	case "--search-depth":
		req.SearchDepth = raw
	case "--topic":
		req.Topic = raw
	}
}
