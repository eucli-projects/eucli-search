package protocol

import (
	"fmt"
	"strings"
	"time"
)

// ExecuteRequest is the unified input passed to any provider (declarative or executable).
type ExecuteRequest struct {
	Operation      string         `json:"operation"`
	Query          string         `json:"query,omitempty"`
	URL            string         `json:"url,omitempty"`
	Mode           string         `json:"mode,omitempty"`
	MaxResults     int            `json:"maxResults,omitempty"`
	TimeoutMs      int64          `json:"timeoutMs"`
	APIKey         string         `json:"apiKey,omitempty"`
	BaseURL        string         `json:"baseUrl,omitempty"`
	IncludeContent bool           `json:"includeContent,omitempty"`
	IncludeAnswer  bool           `json:"includeAnswer,omitempty"`
	TimeRange      string         `json:"timeRange,omitempty"`
	StartDate      string         `json:"startDate,omitempty"`
	EndDate        string         `json:"endDate,omitempty"`
	Language       string         `json:"language,omitempty"`
	Zone           string         `json:"zone,omitempty"`
	Country        string         `json:"country,omitempty"`
	Domain         string         `json:"domain,omitempty"`
	Tag            string         `json:"tag,omitempty"`
	SearchDepth    string         `json:"searchDepth,omitempty"`
	Topic          string         `json:"topic,omitempty"`
	Options        map[string]any `json:"options,omitempty"`
	PluginConfig   map[string]any `json:"pluginConfig,omitempty"`
}

// SearchItem is a single canonical search hit returned by a provider.
type SearchItem struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Snippet     string   `json:"snippet,omitempty"`
	Content     string   `json:"content,omitempty"`
	PublishedAt string   `json:"publishedAt,omitempty"`
	Author      string   `json:"author,omitempty"`
	Score       *float64 `json:"score,omitempty"`
	RRFScore    *float64 `json:"rrfScore,omitempty"`
	Sources     []string `json:"sources,omitempty"`
}

// ExtractDocument represents normalized page content extracted from a URL.
type ExtractDocument struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Content     string `json:"content"`
	ContentType string `json:"contentType,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
	SPAShell    bool   `json:"spaShell,omitempty"`
}

// ProviderError represents a structured failure returned by a provider or executor.
type ProviderError struct {
	Category   string `json:"category"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message"`
	StatusCode int    `json:"statusCode,omitempty"`
	RetryAfter int    `json:"retryAfterSeconds,omitempty"`
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("[%s/%s] %s", e.Category, e.Code, e.Message)
	}
	return fmt.Sprintf("[%s] %s", e.Category, e.Message)
}

// ShouldRotateKey reports whether this error warrants trying the next API key for the same provider.
func (e *ProviderError) ShouldRotateKey() bool {
	if e == nil {
		return false
	}
	return e.Category == ErrCatAuth || e.Category == ErrCatRateLimit || e.Category == ErrCatQuota
}

// ShouldCooldown reports whether this error should place the provider bucket on cooldown.
func (e *ProviderError) ShouldCooldown() bool {
	if e == nil {
		return false
	}
	return e.Category == ErrCatRateLimit || e.Category == ErrCatQuota
}

// ExecuteResult is the canonical output returned by a single provider execution.
type ExecuteResult struct {
	Items       []SearchItem     `json:"items,omitempty"`
	Answer      string           `json:"answer,omitempty"`
	Document    *ExtractDocument `json:"document,omitempty"`
	CostUSD     *float64         `json:"costUsd,omitempty"`
	Credits     *float64         `json:"credits,omitempty"`
	Uncertainty []string         `json:"uncertainty,omitempty"`
	Metadata    map[string]any   `json:"metadata,omitempty"`
}

// WireMessage is the NDJSON envelope exchanged over stdin/stdout with executable plugins.
type WireMessage struct {
	ProtocolVersion int             `json:"protocolVersion"`
	Type            string          `json:"type"`
	RequestID       string          `json:"requestId,omitempty"`
	PluginID        string          `json:"pluginId,omitempty"`
	HostVersion     string          `json:"hostVersion,omitempty"`
	Version         string          `json:"version,omitempty"`
	DataDir         string          `json:"dataDir,omitempty"`
	Capabilities    []string        `json:"capabilities,omitempty"`
	Payload         *ExecuteRequest `json:"payload,omitempty"`
	OK              *bool           `json:"ok,omitempty"`
	Result          *ExecuteResult  `json:"result,omitempty"`
	Error           *ProviderError  `json:"error,omitempty"`
}

// RegistryIndex is the static store catalog hosted in eucli-search-plugins (registry/index.json).
type RegistryIndex struct {
	SchemaVersion int             `json:"schemaVersion"`
	UpdatedAt     string          `json:"updatedAt"`
	Plugins       []RegistryEntry `json:"plugins"`
}

// RegistryEntry describes one plugin in the static store index.
type RegistryEntry struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Kind          string            `json:"kind"`
	Capabilities  []string          `json:"capabilities"`
	Modes         []string          `json:"modes"`
	LatestVersion string            `json:"latestVersion"`
	Versions      []RegistryVersion `json:"versions"`
}

// RegistryVersion describes one published immutable version of a plugin.
type RegistryVersion struct {
	Version          string             `json:"version"`
	ProtocolVersion  int                `json:"protocolVersion"`
	CLICompatibility Compatibility      `json:"cliCompatibility,omitempty"`
	PublishedAt      string             `json:"publishedAt"`
	Artifacts        []RegistryArtifact `json:"artifacts"`
}

// RegistryArtifact points to a downloadable, SHA-256-verified plugin zip archive.
type RegistryArtifact struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Format string `json:"format"`
}

// Validate checks static store index integrity (schema, RFC3339 timestamps, SemVer, SHA-256).
func (idx RegistryIndex) Validate() error {
	if idx.SchemaVersion != 1 {
		return fmt.Errorf("不支持的插件商店索引 schemaVersion %d（仅支持 1）", idx.SchemaVersion)
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(idx.UpdatedAt)); err != nil {
		return fmt.Errorf("插件商店索引 updatedAt 不是合法 RFC3339 时间: %w", err)
	}
	seenID := make(map[string]struct{}, len(idx.Plugins))
	for _, entry := range idx.Plugins {
		if err := ValidatePluginID(entry.ID); err != nil {
			return err
		}
		if _, dup := seenID[entry.ID]; dup {
			return fmt.Errorf("插件商店索引存在重复插件 ID %q", entry.ID)
		}
		seenID[entry.ID] = struct{}{}
		if err := validateRegistryEntry(entry); err != nil {
			return err
		}
	}
	return nil
}

func validateRegistryEntry(entry RegistryEntry) error {
	if _, err := ParseSemVer(entry.LatestVersion); err != nil {
		return fmt.Errorf("插件 %q 的 latestVersion 非法: %w", entry.ID, err)
	}
	if len(entry.Versions) == 0 {
		return fmt.Errorf("插件 %q 缺少任何可下载版本", entry.ID)
	}
	foundLatest := false
	for _, ver := range entry.Versions {
		if _, err := ParseSemVer(ver.Version); err != nil {
			return fmt.Errorf("插件 %q 版本 %q 非法: %w", entry.ID, ver.Version, err)
		}
		if ver.Version == entry.LatestVersion {
			foundLatest = true
		}
		if _, err := time.Parse(time.RFC3339, strings.TrimSpace(ver.PublishedAt)); err != nil {
			return fmt.Errorf("插件 %q@%s 的 publishedAt 非法: %w", entry.ID, ver.Version, err)
		}
		if len(ver.Artifacts) == 0 {
			return fmt.Errorf("插件 %q@%s 缺少 artifacts", entry.ID, ver.Version)
		}
		for _, art := range ver.Artifacts {
			if strings.TrimSpace(art.URL) == "" || art.Size <= 0 {
				return fmt.Errorf("插件 %q@%s 的 artifact 缺少有效 url 或 size", entry.ID, ver.Version)
			}
			if err := ValidateSHA256(art.SHA256); err != nil {
				return fmt.Errorf("插件 %q@%s: %w", entry.ID, ver.Version, err)
			}
		}
	}
	if !foundLatest {
		return fmt.Errorf("插件 %q 的 latestVersion %q 未出现在 versions 列表中", entry.ID, entry.LatestVersion)
	}
	return nil
}
