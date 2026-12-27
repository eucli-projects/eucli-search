package engine

import (
	"context"
	"time"

	"eucli-search/internal/protocol"
	"eucli-search/internal/registry"
)

const (
	StatusOK          = "ok"
	StatusDegraded    = "degraded"
	StatusUnavailable = "unavailable"

	rrfConstantK       = 60.0
	topUpMinRatio      = 0.5
	defaultTopUpBudget = 5 * time.Second
)

// Provider is the runtime abstraction consumed by the search/extract engine.
type Provider interface {
	Manifest() protocol.Manifest
	Keys() []string
	BaseURL() string
	Execute(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error)
}

// LocalFetcher abstracts the built-in zero-cost local page fetch step for extract mode.
type LocalFetcher func(ctx context.Context, targetURL string, timeout time.Duration, maxChars int, allowPrivate bool) (protocol.ExtractDocument, error)

// RunRequest describes one search or extract invocation.
type RunRequest struct {
	Query               string
	URL                 string
	Mode                registry.Mode
	Strategy            registry.MergeStrategy
	StrategyPreset      string
	PinnedProviders     []string
	PreferredProviders  []string
	StrictProviders     bool
	Sources             int
	MaxResults          int
	MaxOutputChars      int
	IncludeContent      bool
	IncludeAnswer       bool
	TimeRange           string
	StartDate           string
	EndDate             string
	Language            string
	Zone                string
	Country             string
	Domain              string
	Tag                 string
	SearchDepth         string
	Topic               string
	Options             map[string]any
	NoTopUp             bool
	AllowPrivateNetwork bool
	Deadline            time.Duration
	AttemptLimit        time.Duration
	StragglerCap        time.Duration
}

// RoutingInfo captures the host-stamped routing decision.
type RoutingInfo struct {
	RequestedMode     registry.Mode          `json:"requestedMode"`
	ResolvedMode      registry.Mode          `json:"resolvedMode"`
	Reason            string                 `json:"reason"`
	Strategy          registry.MergeStrategy `json:"strategy"`
	StrategyPreset    string                 `json:"strategyPreset,omitempty"`
	PinnedProviders   []string               `json:"pinnedProviders,omitempty"`
	ResolvedProviders []string               `json:"resolvedProviders,omitempty"`
	FreshnessHint     string                 `json:"freshnessHint,omitempty"`
}

// AttemptRecord records one concrete upstream attempt (per provider / per API key index).
type AttemptRecord struct {
	Provider      string   `json:"provider"`
	KeyIndex      *int     `json:"keyIndex,omitempty"`
	Keyed         bool     `json:"keyed"`
	Transport     string   `json:"transport"`
	OK            bool     `json:"ok"`
	ErrorCategory string   `json:"errorCategory,omitempty"`
	Error         string   `json:"error,omitempty"`
	DurationMs    int64    `json:"durationMs"`
	ResultsCount  int      `json:"resultsCount"`
	CostUSD       *float64 `json:"costUsd,omitempty"`
	Credits       *float64 `json:"credits,omitempty"`
}

// AnswerEntry holds a direct answer produced by an answering provider.
type AnswerEntry struct {
	Provider string `json:"provider"`
	Text     string `json:"text"`
}

// RunResponse is the authoritative, host-stamped output envelope for search and extract.
type RunResponse struct {
	Operation   string                    `json:"operation"`
	Query       string                    `json:"query,omitempty"`
	URL         string                    `json:"url,omitempty"`
	Status      string                    `json:"status"`
	Routing     RoutingInfo               `json:"routing"`
	Results     []protocol.SearchItem     `json:"results,omitempty"`
	Answers     []AnswerEntry             `json:"answers,omitempty"`
	Document    *protocol.ExtractDocument `json:"document,omitempty"`
	Attempts    []AttemptRecord           `json:"attempts"`
	TimedOut    []string                  `json:"timedOut,omitempty"`
	Warnings    []string                  `json:"warnings"`
	Uncertainty []string                  `json:"uncertainty"`
	Truncated   bool                      `json:"truncated,omitempty"`
	TotalCost   float64                   `json:"totalCostUsd,omitempty"`
	DurationMs  int64                     `json:"durationMs"`
}
