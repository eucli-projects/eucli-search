package cli

import (
	"fmt"
	"io"
	"strings"

	"eucli-search/internal/engine"
)

func renderRunResponseText(w io.Writer, resp engine.RunResponse, compact bool) {
	if resp.Operation == "extract" {
		renderExtractText(w, resp)
		return
	}
	stratLabel := string(resp.Routing.Strategy)
	if resp.Routing.StrategyPreset != "" {
		stratLabel = fmt.Sprintf("%s/%s", resp.Routing.StrategyPreset, resp.Routing.Strategy)
	}
	_, _ = fmt.Fprintf(w, "状态: %s | 模式: %s (%s) | 命中: %d | 耗时: %dms\n",
		resp.Status, resp.Routing.ResolvedMode, stratLabel, len(resp.Results), resp.DurationMs)
	for _, ans := range resp.Answers {
		_, _ = fmt.Fprintf(w, "\n[直接回答 · %s]\n%s\n", ans.Provider, ans.Text)
	}
	for idx, item := range resp.Results {
		_, _ = fmt.Fprintf(w, "\n[%d] %s\n    %s", idx+1, item.Title, item.URL)
		if len(item.Sources) > 0 {
			_, _ = fmt.Fprintf(w, " [%s]", strings.Join(item.Sources, ","))
		}
		_, _ = fmt.Fprintln(w)
		if item.Snippet != "" {
			_, _ = fmt.Fprintf(w, "    %s\n", item.Snippet)
		}
		if !compact && item.Content != "" && item.Content != item.Snippet {
			_, _ = fmt.Fprintf(w, "    正文: %s\n", item.Content)
		}
	}
	for _, warn := range resp.Warnings {
		_, _ = fmt.Fprintf(w, "\n[警告] %s\n", warn)
	}
	for _, unc := range resp.Uncertainty {
		_, _ = fmt.Fprintf(w, "\n[不确定性] %s\n", unc)
	}
}

func renderExtractText(w io.Writer, resp engine.RunResponse) {
	_, _ = fmt.Fprintf(w, "状态: %s | URL: %s | 耗时: %dms\n", resp.Status, resp.URL, resp.DurationMs)
	if resp.Document != nil {
		if resp.Document.Title != "" {
			_, _ = fmt.Fprintf(w, "标题: %s\n", resp.Document.Title)
		}
		_, _ = fmt.Fprintf(w, "\n%s\n", resp.Document.Content)
	}
	for _, warn := range resp.Warnings {
		_, _ = fmt.Fprintf(w, "\n[警告] %s\n", warn)
	}
}

func compactRunResponse(resp engine.RunResponse) map[string]any {
	out := map[string]any{
		"status":   resp.Status,
		"mode":     resp.Routing.ResolvedMode,
		"strategy": resp.Routing.Strategy,
	}
	if resp.Routing.StrategyPreset != "" {
		out["strategyPreset"] = resp.Routing.StrategyPreset
	}
	if resp.Document != nil {
		out["document"] = map[string]any{
			"url":       resp.Document.URL,
			"title":     resp.Document.Title,
			"content":   resp.Document.Content,
			"truncated": resp.Document.Truncated,
		}
	}
	if len(resp.Results) > 0 {
		items := make([]map[string]any, 0, len(resp.Results))
		for _, it := range resp.Results {
			row := map[string]any{"title": it.Title, "url": it.URL, "snippet": it.Snippet}
			if len(it.Sources) > 0 {
				row["sources"] = it.Sources
			}
			items = append(items, row)
		}
		out["results"] = items
	}
	if len(resp.Answers) > 0 {
		out["answers"] = resp.Answers
	}
	if len(resp.Warnings) > 0 {
		out["warnings"] = resp.Warnings
	}
	if len(resp.Uncertainty) > 0 {
		out["uncertainty"] = resp.Uncertainty
	}
	return out
}
