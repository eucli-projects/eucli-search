package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"eucli-search/internal/cooldown"
	"eucli-search/internal/dispatch"
	"eucli-search/internal/pluginexec"
	"eucli-search/internal/protocol"
	"eucli-search/internal/redact"
	"eucli-search/internal/registry"
)

// Runner orchestrates multi-provider search and extraction with RRF fusion, race, round-robin, failover, key rotation, and cooldowns.
type Runner struct {
	providers  []Provider
	cooldowns  *cooldown.Store
	cursors    *dispatch.CursorStore
	redactor   *redact.Redactor
	localFetch LocalFetcher
}

// NewRunner constructs a search/extract Runner without persistent round-robin cursors.
func NewRunner(providers []Provider, cd *cooldown.Store, redactor *redact.Redactor, localFetch LocalFetcher) *Runner {
	return NewRunnerWithCursors(providers, cd, nil, redactor, localFetch)
}

// NewRunnerWithCursors constructs a search/extract Runner with an optional persistent round-robin cursor store.
func NewRunnerWithCursors(providers []Provider, cd *cooldown.Store, cursors *dispatch.CursorStore, redactor *redact.Redactor, localFetch LocalFetcher) *Runner {
	if redactor == nil {
		redactor = redact.New()
	}
	return &Runner{
		providers:  providers,
		cooldowns:  cd,
		cursors:    cursors,
		redactor:   redactor,
		localFetch: localFetch,
	}
}

// Run executes a search or extract request according to the authoritative mode registry and request policy.
func (r *Runner) Run(ctx context.Context, req RunRequest) RunResponse {
	started := time.Now()
	input := req.Query
	if input == "" {
		input = req.URL
	}
	decision := registry.Route(req.Mode, input, req.TimeRange)
	spec, _ := registry.Lookup(decision.ResolvedMode)

	strategy := req.Strategy
	if strategy == "" {
		strategy = spec.DefaultMerge
	}
	if len(req.PinnedProviders) == 1 && strategy == registry.StrategyFused {
		strategy = registry.StrategySingle
	}

	resp := RunResponse{
		Operation: protocol.CapSearch,
		Query:     req.Query,
		URL:       req.URL,
		Status:    StatusUnavailable,
		Routing: RoutingInfo{
			RequestedMode:   decision.RequestedMode,
			ResolvedMode:    decision.ResolvedMode,
			Reason:          decision.Reason,
			Strategy:        strategy,
			StrategyPreset:  req.StrategyPreset,
			PinnedProviders: req.PinnedProviders,
			FreshnessHint:   decision.FreshnessHint,
		},
		Attempts:    []AttemptRecord{},
		Warnings:    []string{},
		Uncertainty: []string{},
	}

	deadline := req.Deadline
	if deadline <= 0 {
		deadline = spec.Deadline
	}
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	if decision.ResolvedMode == registry.ModeExtract {
		resp.Operation = protocol.CapExtract
		if resp.URL == "" {
			resp.URL = strings.TrimSpace(req.Query)
			resp.Query = ""
		}
		req.URL = resp.URL
		req.Query = ""
		r.runExtract(runCtx, req, decision, spec, &resp)
		resp.DurationMs = time.Since(started).Milliseconds()
		return resp
	}

	eligible, warnings := r.selectEligible(protocol.CapSearch, decision.ResolvedMode, req.PinnedProviders)
	resp.Warnings = append(resp.Warnings, warnings...)
	if len(req.PinnedProviders) == 0 && len(req.PreferredProviders) > 0 {
		var orderWarn []string
		eligible, orderWarn = orderEligibleProviders(eligible, req.PreferredProviders, req.StrictProviders)
		resp.Warnings = append(resp.Warnings, orderWarn...)
	}
	if len(eligible) == 0 {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("当前没有可用于模式 %q 的已安装供应商插件（请先运行 esearch plugin install 或检查密钥、冷却与策略白名单）", decision.ResolvedMode))
		resp.DurationMs = time.Since(started).Milliseconds()
		return resp
	}
	if strategy == registry.StrategyRoundRobin {
		eligible = r.rotateRoundRobin(eligible, req.StrategyPreset, decision.ResolvedMode, &resp)
	}
	resp.Routing.ResolvedProviders = providerIDs(eligible)

	switch strategy {
	case registry.StrategyFused:
		r.runFused(runCtx, req, decision, spec, eligible, &resp)
	case registry.StrategyRace:
		r.runRace(runCtx, req, decision, spec, eligible, &resp)
	case registry.StrategySingle:
		r.runChain(runCtx, req, decision, spec, eligible[:1], true, &resp)
	case registry.StrategyRoundRobin:
		r.runChain(runCtx, req, decision, spec, eligible, req.NoTopUp || len(req.PinnedProviders) > 0, &resp)
	default:
		r.runChain(runCtx, req, decision, spec, eligible, req.NoTopUp || len(req.PinnedProviders) > 0, &resp)
	}

	applyOutputBudget(&resp, req.MaxOutputChars)
	resp.DurationMs = time.Since(started).Milliseconds()
	return resp
}

func (r *Runner) selectEligible(capName string, mode registry.Mode, pinned []string) ([]Provider, []string) {
	var warnings []string
	var candidates []Provider
	if len(pinned) > 0 {
		byID := make(map[string]Provider, len(r.providers))
		for _, p := range r.providers {
			byID[p.Manifest().ID] = p
		}
		for _, rawID := range pinned {
			id := strings.ToLower(strings.TrimSpace(rawID))
			p, ok := byID[id]
			if !ok {
				warnings = append(warnings, fmt.Sprintf("指定的供应商插件 %q 未安装或已停用", id))
				continue
			}
			if !p.Manifest().HasCapability(capName) {
				warnings = append(warnings, fmt.Sprintf("指定的供应商插件 %q 不支持能力 %q", id, capName))
				continue
			}
			candidates = append(candidates, p)
		}
	} else {
		for _, p := range r.providers {
			m := p.Manifest()
			if !m.HasCapability(capName) {
				continue
			}
			if capName == protocol.CapSearch && !m.SupportsMode(string(mode)) {
				continue
			}
			candidates = append(candidates, p)
		}
	}

	eligible := make([]Provider, 0, len(candidates))
	for _, p := range candidates {
		m := p.Manifest()
		keys := p.Keys()
		keyed := len(keys) > 0
		if m.Auth.Required && !keyed && !m.Auth.AllowAnonymous {
			warnings = append(warnings, fmt.Sprintf("跳过 %s：缺少 API Key", m.ID))
			continue
		}
		if len(pinned) == 0 && r.cooldowns != nil {
			if cooling, entry, err := r.cooldowns.IsCooling(m.ID, keyed); err == nil && cooling {
				warnings = append(warnings, fmt.Sprintf("跳过 %s：处于冷却期至 %s（原因: %s）", m.ID, entry.Until.Format(time.RFC3339), entry.Reason))
				continue
			}
		}
		eligible = append(eligible, p)
	}
	return eligible, warnings
}

type providerOutcome struct {
	providerID string
	result     protocol.ExecuteResult
	attempts   []AttemptRecord
	ok         bool
}

func (r *Runner) runFused(ctx context.Context, req RunRequest, decision registry.AutoDecision, spec registry.ModeSpec, eligible []Provider, resp *RunResponse) {
	sources := req.Sources
	if sources <= 0 {
		sources = spec.DefaultSources
	}
	if len(req.PinnedProviders) > 0 {
		sources = len(eligible)
	}
	if sources > len(eligible) {
		sources = len(eligible)
	}
	selected := eligible[:sources]

	stragglerCap := req.StragglerCap
	if stragglerCap <= 0 {
		stragglerCap = spec.StragglerCap
	}

	outCh := make(chan providerOutcome, len(selected))
	pending := make(map[string]struct{}, len(selected))
	var wg sync.WaitGroup
	for _, p := range selected {
		id := p.Manifest().ID
		pending[id] = struct{}{}
		wg.Add(1)
		go func(prov Provider) {
			defer wg.Done()
			res, attempts, ok := r.callProviderWithRotation(ctx, prov, req, decision, spec, protocol.CapSearch)
			outCh <- providerOutcome{providerID: prov.Manifest().ID, result: res, attempts: attempts, ok: ok}
		}(p)
	}
	go func() {
		wg.Wait()
		close(outCh)
	}()

	var sets []providerResultSet
	var stragglerTimer *time.Timer
	var stragglerC <-chan time.Time
	defer func() {
		if stragglerTimer != nil {
			stragglerTimer.Stop()
		}
	}()

	collect := true
	for collect && len(pending) > 0 {
		select {
		case oc, open := <-outCh:
			if !open {
				collect = false
				break
			}
			delete(pending, oc.providerID)
			resp.Attempts = append(resp.Attempts, oc.attempts...)
			accumulateCosts(resp, oc.attempts)
			if oc.ok {
				sets = append(sets, providerResultSet{providerID: oc.providerID, items: stampSource(oc.providerID, oc.result.Items)})
				if oc.result.Answer != "" {
					resp.Answers = append(resp.Answers, AnswerEntry{Provider: oc.providerID, Text: oc.result.Answer})
				}
				resp.Uncertainty = append(resp.Uncertainty, oc.result.Uncertainty...)
				if stragglerCap > 0 && stragglerTimer == nil && len(pending) > 0 {
					stragglerTimer = time.NewTimer(stragglerCap)
					stragglerC = stragglerTimer.C
				}
			}
		case <-stragglerC:
			collect = false
		case <-ctx.Done():
			collect = false
		}
	}

	for id := range pending {
		resp.TimedOut = append(resp.TimedOut, id)
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("供应商 %s 超过并发等待截断时限，已先返回其余引擎结果", id))
	}
	if len(sets) > 0 {
		resp.Results = fuseRRF(sets, req.MaxResults)
		resp.Status = StatusOK
		if len(resp.Results) == 0 {
			resp.Uncertainty = append(resp.Uncertainty, "所有已响应的供应商均返回空结果")
		}
	}
}

func (r *Runner) runChain(ctx context.Context, req RunRequest, decision registry.AutoDecision, spec registry.ModeSpec, eligible []Provider, disableTopUp bool, resp *RunResponse) {
	var collected []protocol.SearchItem
	minTarget := int(float64(req.MaxResults) * topUpMinRatio)
	succeeded := false

	for idx, prov := range eligible {
		if ctx.Err() != nil {
			resp.TimedOut = append(resp.TimedOut, prov.Manifest().ID)
			break
		}
		callCtx := ctx
		var cancel context.CancelFunc
		if succeeded {
			callCtx, cancel = context.WithTimeout(ctx, defaultTopUpBudget)
		}
		res, attempts, ok := r.callProviderWithRotation(callCtx, prov, req, decision, spec, protocol.CapSearch)
		if cancel != nil {
			cancel()
		}
		resp.Attempts = append(resp.Attempts, attempts...)
		accumulateCosts(resp, attempts)
		if !ok {
			if idx+1 < len(eligible) {
				resp.Warnings = append(resp.Warnings, fmt.Sprintf("供应商 %s 调用失败，已自动降级切换下一供应商", prov.Manifest().ID))
			}
			continue
		}
		succeeded = true
		if res.Answer != "" {
			resp.Answers = append(resp.Answers, AnswerEntry{Provider: prov.Manifest().ID, Text: res.Answer})
		}
		resp.Uncertainty = append(resp.Uncertainty, res.Uncertainty...)
		stamped := stampSource(prov.Manifest().ID, res.Items)
		collected = mergeChainDedup(collected, stamped, req.MaxResults)

		if disableTopUp || req.MaxResults <= 0 || len(collected) >= minTarget {
			break
		}
		if idx+1 < len(eligible) {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("供应商 %s 仅返回 %d 条结果，自动向后续供应商补量", prov.Manifest().ID, len(collected)))
		}
	}

	if succeeded {
		resp.Results = collected
		resp.Status = StatusOK
		if len(resp.Results) == 0 {
			resp.Uncertainty = append(resp.Uncertainty, "供应商返回成功但未命中任何结果")
		}
	}
}

func (r *Runner) runExtract(ctx context.Context, req RunRequest, decision registry.AutoDecision, spec registry.ModeSpec, resp *RunResponse) {
	if len(req.PinnedProviders) == 0 && !req.StrictProviders && r.localFetch != nil {
		if r.tryLocalExtract(ctx, req, spec, resp) {
			return
		}
	}

	eligible, warnings := r.selectEligible(protocol.CapExtract, registry.ModeExtract, req.PinnedProviders)
	resp.Warnings = append(resp.Warnings, warnings...)
	if len(req.PinnedProviders) == 0 && len(req.PreferredProviders) > 0 {
		var orderWarn []string
		eligible, orderWarn = orderEligibleProviders(eligible, req.PreferredProviders, req.StrictProviders)
		resp.Warnings = append(resp.Warnings, orderWarn...)
	}
	if resp.Routing.Strategy == registry.StrategyRoundRobin {
		eligible = r.rotateRoundRobin(eligible, req.StrategyPreset, registry.ModeExtract, resp)
	}
	if resp.Routing.Strategy == registry.StrategySingle && len(eligible) > 1 {
		eligible = eligible[:1]
	}
	resp.Routing.ResolvedProviders = providerIDs(eligible)
	for _, prov := range eligible {
		if ctx.Err() != nil {
			resp.TimedOut = append(resp.TimedOut, prov.Manifest().ID)
			break
		}
		res, attempts, ok := r.callProviderWithRotation(ctx, prov, req, decision, spec, protocol.CapExtract)
		resp.Attempts = append(resp.Attempts, attempts...)
		accumulateCosts(resp, attempts)
		if ok && res.Document != nil && strings.TrimSpace(res.Document.Content) != "" {
			applyDocumentBudget(res.Document, req.MaxOutputChars)
			resp.Document = res.Document
			resp.Status = StatusOK
			resp.Truncated = res.Document.Truncated
			return
		}
	}
	if resp.Document != nil && resp.Document.SPAShell {
		resp.Status = StatusDegraded
		resp.Warnings = append(resp.Warnings, "无可用外部正文提取插件，已退回返回本地抓取的薄文本")
	}
}

func (r *Runner) tryLocalExtract(ctx context.Context, req RunRequest, spec registry.ModeSpec, resp *RunResponse) bool {
	started := time.Now()
	budget := req.AttemptLimit
	if budget <= 0 {
		budget = spec.AttemptBudget
	}
	doc, err := r.localFetch(ctx, resp.URL, budget, req.MaxOutputChars, req.AllowPrivateNetwork)
	dur := time.Since(started).Milliseconds()
	if err == nil && strings.TrimSpace(doc.Content) != "" && !doc.SPAShell {
		resp.Attempts = append(resp.Attempts, AttemptRecord{
			Provider:     "local-fetch",
			Transport:    "builtin-local",
			OK:           true,
			DurationMs:   dur,
			ResultsCount: 1,
		})
		resp.Document = &doc
		resp.Status = StatusOK
		resp.Truncated = doc.Truncated
		return true
	}

	reason := localExtractFailReason(err, doc, r.redactor, resp)
	resp.Attempts = append(resp.Attempts, AttemptRecord{
		Provider:      "local-fetch",
		Transport:     "builtin-local",
		OK:            false,
		ErrorCategory: protocol.ErrCatUpstream,
		Error:         reason,
		DurationMs:    dur,
	})
	if err == nil && doc.SPAShell {
		resp.Document = &doc
	}
	return false
}

func localExtractFailReason(err error, doc protocol.ExtractDocument, redactor *redact.Redactor, resp *RunResponse) string {
	if err != nil {
		return redactor.Text(err.Error())
	}
	if doc.SPAShell {
		resp.Uncertainty = append(resp.Uncertainty, "目标页面疑似动态渲染空壳")
		return "疑似客户端渲染（SPA）空壳页面，尝试降级至外部提取插件"
	}
	return "本地提取正文为空"
}

func (r *Runner) callProviderWithRotation(ctx context.Context, prov Provider, req RunRequest, decision registry.AutoDecision, spec registry.ModeSpec, op string) (protocol.ExecuteResult, []AttemptRecord, bool) {
	m := prov.Manifest()
	keys := prov.Keys()
	keyed := len(keys) > 0
	keySlots := keys
	if len(keySlots) == 0 {
		keySlots = []string{""}
	}

	attemptBudget := req.AttemptLimit
	if attemptBudget <= 0 {
		attemptBudget = spec.AttemptBudget
	}
	maxRes := req.MaxResults
	if maxRes <= 0 {
		maxRes = m.Limits.DefaultMaxResults
	}
	if m.Limits.MaxResults > 0 && maxRes > m.Limits.MaxResults {
		maxRes = m.Limits.MaxResults
	}

	var attempts []AttemptRecord
	var lastCooldownErr *protocol.ProviderError

	for idx, key := range keySlots {
		if ctx.Err() != nil {
			break
		}
		started := time.Now()
		execReq := buildExecuteRequest(req, decision, op, m, prov.BaseURL(), key, maxRes, attemptBudget)
		res, err := prov.Execute(ctx, execReq)
		dur := time.Since(started).Milliseconds()

		rec := AttemptRecord{
			Provider:   m.ID,
			Keyed:      keyed,
			Transport:  m.Kind,
			DurationMs: dur,
		}
		if len(keys) > 1 {
			kIdx := idx
			rec.KeyIndex = &kIdx
		}
		if err == nil {
			rec.OK = true
			rec.ResultsCount = len(res.Items)
			if op == protocol.CapExtract && res.Document != nil {
				rec.ResultsCount = 1
			}
			rec.CostUSD = res.CostUSD
			rec.Credits = res.Credits
			attempts = append(attempts, rec)
			return res, attempts, true
		}

		pe := pluginexec.AsProviderError(err)
		if pe != nil {
			rec.ErrorCategory = pe.Category
		} else {
			rec.ErrorCategory = protocol.ErrCatUpstream
		}
		rec.Error = r.redactor.Text(err.Error())
		attempts = append(attempts, rec)

		if pe != nil && pe.ShouldCooldown() {
			lastCooldownErr = pe
		}
		if pe == nil || !pe.ShouldRotateKey() || idx+1 >= len(keySlots) {
			break
		}
	}

	if lastCooldownErr != nil && r.cooldowns != nil {
		hint := time.Duration(lastCooldownErr.RetryAfter) * time.Second
		_, _ = r.cooldowns.RecordWithHint(m.ID, keyed, r.redactor.Text(lastCooldownErr.Message), hint)
	}
	return protocol.ExecuteResult{}, attempts, false
}

func buildExecuteRequest(req RunRequest, decision registry.AutoDecision, op string, m protocol.Manifest, baseURL, apiKey string, maxRes int, budget time.Duration) protocol.ExecuteRequest {
	timeRange := req.TimeRange
	if timeRange == "" && req.StartDate == "" && req.EndDate == "" && decision.RequestedMode == registry.ModeAuto {
		timeRange = decision.FreshnessHint
	}
	resolvedMode := string(decision.ResolvedMode)
	if resolvedMode == "" {
		resolvedMode = string(req.Mode)
	}
	scopedOpts, _ := protocol.ResolveRequestOptions(m, req.Options)
	return protocol.ExecuteRequest{
		Operation:      op,
		Query:          req.Query,
		URL:            req.URL,
		Mode:           resolvedMode,
		MaxResults:     maxRes,
		TimeoutMs:      budget.Milliseconds(),
		APIKey:         apiKey,
		BaseURL:        baseURL,
		IncludeContent: req.IncludeContent,
		IncludeAnswer:  req.IncludeAnswer,
		TimeRange:      timeRange,
		StartDate:      req.StartDate,
		EndDate:        req.EndDate,
		Language:       req.Language,
		Zone:           req.Zone,
		Country:        req.Country,
		Domain:         req.Domain,
		Tag:            req.Tag,
		SearchDepth:    req.SearchDepth,
		Topic:          req.Topic,
		Options:        scopedOpts,
		PluginConfig:   m.ConfigDefaults,
	}
}

func applyDocumentBudget(doc *protocol.ExtractDocument, maxChars int) {
	if doc == nil || maxChars <= 0 {
		return
	}
	runes := []rune(doc.Content)
	if len(runes) <= maxChars {
		return
	}
	doc.Content = string(runes[:maxChars])
	doc.Truncated = true
}

func stampSource(providerID string, items []protocol.SearchItem) []protocol.SearchItem {
	out := make([]protocol.SearchItem, len(items))
	for i, item := range items {
		cp := item
		if len(cp.Sources) == 0 {
			cp.Sources = []string{providerID}
		}
		out[i] = cp
	}
	return out
}

func accumulateCosts(resp *RunResponse, attempts []AttemptRecord) {
	for _, a := range attempts {
		if a.CostUSD != nil {
			resp.TotalCost += *a.CostUSD
		}
	}
}

func applyOutputBudget(resp *RunResponse, maxChars int) {
	if maxChars <= 0 || len(resp.Results) == 0 {
		return
	}
	used := 0
	kept := make([]protocol.SearchItem, 0, len(resp.Results))
	for _, item := range resp.Results {
		size := len([]rune(item.Title)) + len([]rune(item.URL)) + len([]rune(item.Snippet)) + len([]rune(item.Content))
		if used+size > maxChars && len(kept) > 0 {
			resp.Truncated = true
			break
		}
		used += size
		kept = append(kept, item)
	}
	resp.Results = kept
}
