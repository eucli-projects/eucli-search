package engine

import (
	"context"
	"fmt"
	"sync"

	"eucli-search/internal/dispatch"
	"eucli-search/internal/protocol"
	"eucli-search/internal/registry"
)

func orderEligibleProviders(eligible []Provider, preferred []string, strict bool) ([]Provider, []string) {
	if len(preferred) == 0 || len(eligible) == 0 {
		return eligible, nil
	}
	byID := make(map[string]Provider, len(eligible))
	availIDs := make([]string, 0, len(eligible))
	for _, p := range eligible {
		id := p.Manifest().ID
		byID[id] = p
		availIDs = append(availIDs, id)
	}
	orderedIDs, warnings := dispatch.OrderIDs(availIDs, preferred, strict)
	ordered := make([]Provider, 0, len(orderedIDs))
	for _, id := range orderedIDs {
		if p, ok := byID[id]; ok {
			ordered = append(ordered, p)
		}
	}
	return ordered, warnings
}

func providerIDs(providers []Provider) []string {
	out := make([]string, 0, len(providers))
	for _, p := range providers {
		out = append(out, p.Manifest().ID)
	}
	return out
}

func (r *Runner) rotateRoundRobin(eligible []Provider, presetName string, mode registry.Mode, resp *RunResponse) []Provider {
	if len(eligible) <= 1 || r.cursors == nil {
		return eligible
	}
	scope := dispatch.ScopeKey(presetName, mode)
	offset, err := r.cursors.NextOffset(scope, len(eligible))
	if err != nil {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("读取轮询游标失败，本次按当前顺位执行: %v", err))
		return eligible
	}
	return dispatch.RotateSlice(eligible, offset)
}

func (r *Runner) runRace(ctx context.Context, req RunRequest, decision registry.AutoDecision, spec registry.ModeSpec, eligible []Provider, resp *RunResponse) {
	fanout := req.Sources
	if fanout <= 0 {
		fanout = dispatch.DefaultRaceFanout
	}
	if len(req.PinnedProviders) > 0 {
		fanout = len(eligible)
	}
	if fanout > len(eligible) {
		fanout = len(eligible)
	}
	selected := eligible[:fanout]

	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()

	outCh := make(chan providerOutcome, len(selected))
	var wg sync.WaitGroup
	for _, p := range selected {
		wg.Add(1)
		go func(prov Provider) {
			defer wg.Done()
			res, attempts, ok := r.callProviderWithRotation(raceCtx, prov, req, decision, spec, protocol.CapSearch)
			outCh <- providerOutcome{providerID: prov.Manifest().ID, result: res, attempts: attempts, ok: ok}
		}(p)
	}
	go func() {
		wg.Wait()
		close(outCh)
	}()

	remaining := len(selected)
	for remaining > 0 {
		select {
		case oc, open := <-outCh:
			if !open {
				return
			}
			remaining--
			resp.Attempts = append(resp.Attempts, oc.attempts...)
			accumulateCosts(resp, oc.attempts)
			if !oc.ok {
				continue
			}
			raceCancel()
			stamped := stampSource(oc.providerID, oc.result.Items)
			if req.MaxResults > 0 && len(stamped) > req.MaxResults {
				stamped = stamped[:req.MaxResults]
			}
			resp.Results = stamped
			if oc.result.Answer != "" {
				resp.Answers = append(resp.Answers, AnswerEntry{Provider: oc.providerID, Text: oc.result.Answer})
			}
			resp.Uncertainty = append(resp.Uncertainty, oc.result.Uncertainty...)
			resp.Status = StatusOK
			if len(resp.Results) == 0 {
				resp.Uncertainty = append(resp.Uncertainty, "竞速胜出供应商返回空结果")
			}
			return
		case <-ctx.Done():
			return
		}
	}
}
