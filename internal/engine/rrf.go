package engine

import (
	"net/url"
	"sort"
	"strings"

	"eucli-search/internal/protocol"
)

type providerResultSet struct {
	providerID string
	items      []protocol.SearchItem
}

func fuseRRF(sets []providerResultSet, limit int) []protocol.SearchItem {
	type acc struct {
		item     protocol.SearchItem
		rrfScore float64
		sources  map[string]struct{}
		firstIdx int
	}
	merged := make(map[string]*acc)
	order := 0

	for _, set := range sets {
		for rank, item := range set.items {
			key := canonicalResultKey(item)
			score := 1.0 / (rrfConstantK + float64(rank+1))
			existing, ok := merged[key]
			if !ok {
				cp := item
				merged[key] = &acc{
					item:     cp,
					rrfScore: score,
					sources:  map[string]struct{}{set.providerID: {}},
					firstIdx: order,
				}
				order++
				continue
			}
			existing.rrfScore += score
			existing.sources[set.providerID] = struct{}{}
			if len(item.Content) > len(existing.item.Content) {
				existing.item.Content = item.Content
			}
			if len(item.Snippet) > len(existing.item.Snippet) {
				existing.item.Snippet = item.Snippet
			}
			if existing.item.Title == "" && item.Title != "" {
				existing.item.Title = item.Title
			}
			if existing.item.PublishedAt == "" && item.PublishedAt != "" {
				existing.item.PublishedAt = item.PublishedAt
			}
			if existing.item.Author == "" && item.Author != "" {
				existing.item.Author = item.Author
			}
		}
	}

	list := make([]*acc, 0, len(merged))
	for _, a := range merged {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].rrfScore != list[j].rrfScore {
			return list[i].rrfScore > list[j].rrfScore
		}
		if len(list[i].sources) != len(list[j].sources) {
			return len(list[i].sources) > len(list[j].sources)
		}
		return list[i].firstIdx < list[j].firstIdx
	})

	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	out := make([]protocol.SearchItem, 0, len(list))
	for _, a := range list {
		srcs := make([]string, 0, len(a.sources))
		for s := range a.sources {
			srcs = append(srcs, s)
		}
		sort.Strings(srcs)
		rrf := a.rrfScore
		a.item.RRFScore = &rrf
		a.item.Sources = srcs
		out = append(out, a.item)
	}
	return out
}

func mergeChainDedup(primary, extra []protocol.SearchItem, limit int) []protocol.SearchItem {
	seen := make(map[string]struct{}, len(primary)+len(extra))
	out := make([]protocol.SearchItem, 0, len(primary)+len(extra))
	appendUnique := func(items []protocol.SearchItem) {
		for _, item := range items {
			key := canonicalResultKey(item)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, item)
			if limit > 0 && len(out) >= limit {
				return
			}
		}
	}
	appendUnique(primary)
	if limit <= 0 || len(out) < limit {
		appendUnique(extra)
	}
	return out
}

func canonicalResultKey(item protocol.SearchItem) string {
	cleanURL := strings.TrimSpace(item.URL)
	if cleanURL != "" {
		if u, err := url.Parse(cleanURL); err == nil && u.Host != "" {
			host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
			pathPart := strings.TrimRight(u.Path, "/")
			q := u.Query()
			for _, tracking := range []string{"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content", "ref"} {
				q.Del(tracking)
			}
			encoded := q.Encode()
			if encoded != "" {
				return host + pathPart + "?" + encoded
			}
			return host + pathPart
		}
		return strings.ToLower(strings.TrimRight(cleanURL, "/"))
	}
	return "title:" + strings.ToLower(strings.TrimSpace(item.Title))
}
