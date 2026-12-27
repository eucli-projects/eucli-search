package store

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"eucli-search/internal/datadir"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/identity"
	"eucli-search/internal/protocol"
	"eucli-search/internal/registry"
)

const (
	DefaultMaxResults     = 8
	DefaultSources        = 3
	DefaultMaxOutputChars = 20000
)

// ProviderSettings stores user-configured credentials, enablement, and endpoint overrides for one plugin.
type ProviderSettings struct {
	Enabled *bool          `json:"enabled,omitempty"`
	APIKeys []string       `json:"apiKeys,omitempty"`
	BaseURL string         `json:"baseUrl,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

// IsEnabled returns true unless explicitly disabled by user configuration.
func (p ProviderSettings) IsEnabled() bool {
	if p.Enabled == nil {
		return true
	}
	return *p.Enabled
}

// Config holds portable CLI configuration with monotonic optimistic-lock versioning.
type Config struct {
	Version               int                         `json:"version"`
	LogLevel              string                      `json:"logLevel"`
	Note                  string                      `json:"note"`
	RegistrySource        string                      `json:"registrySource,omitempty"`
	DefaultMode           string                      `json:"defaultMode,omitempty"`
	DefaultStrategy       string                      `json:"defaultStrategy,omitempty"`
	DefaultSources        int                         `json:"defaultSources,omitempty"`
	DefaultMaxResults     int                         `json:"defaultMaxResults,omitempty"`
	DefaultMaxOutputChars int                         `json:"defaultMaxOutputChars,omitempty"`
	Providers             map[string]ProviderSettings `json:"providers,omitempty"`
}

// DefaultConfig returns the clean stranger-perspective initial configuration.
func DefaultConfig() Config {
	return Config{
		Version:               0,
		LogLevel:              "info",
		Note:                  "",
		RegistrySource:        identity.DefaultRegistrySource,
		DefaultMode:           string(registry.ModeAuto),
		DefaultStrategy:       "",
		DefaultSources:        DefaultSources,
		DefaultMaxResults:     DefaultMaxResults,
		DefaultMaxOutputChars: DefaultMaxOutputChars,
		Providers:             map[string]ProviderSettings{},
	}
}

// EffectiveRegistrySource returns the configured plugin store index source or the built-in official default.
func (c Config) EffectiveRegistrySource() string {
	if strings.TrimSpace(c.RegistrySource) != "" {
		return strings.TrimSpace(c.RegistrySource)
	}
	return identity.DefaultRegistrySource
}

// ProviderConfig returns settings for pluginID (default enabled when absent).
func (c Config) ProviderConfig(pluginID string) ProviderSettings {
	if c.Providers == nil {
		return ProviderSettings{}
	}
	return c.Providers[strings.ToLower(strings.TrimSpace(pluginID))]
}

// ResolveAPIKeys returns deduplicated keys for a plugin with ENV vars taking precedence over config.
func (c Config) ResolveAPIKeys(m protocol.Manifest) []string {
	var raw []string
	for _, envName := range m.Auth.EnvVars {
		if val := strings.TrimSpace(os.Getenv(envName)); val != "" {
			raw = append(raw, SplitCommaKeys(val)...)
		}
	}
	prov := c.ProviderConfig(m.ID)
	for _, k := range prov.APIKeys {
		raw = append(raw, SplitCommaKeys(k)...)
	}
	return dedupeStrings(raw)
}

// AllSecretValues collects every configured or ENV-supplied API key across all installed plugins for redaction.
func (c Config) AllSecretValues(manifests []protocol.Manifest) []string {
	var all []string
	for _, m := range manifests {
		all = append(all, c.ResolveAPIKeys(m)...)
	}
	for _, prov := range c.Providers {
		for _, k := range prov.APIKeys {
			all = append(all, SplitCommaKeys(k)...)
		}
	}
	return dedupeStrings(all)
}

// SplitCommaKeys splits comma-separated API keys while trimming whitespace.
func SplitCommaKeys(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" {
			continue
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// Validate enforces strict schema invariants on Config.
func (c Config) Validate() error {
	if c.Version < 0 {
		return fmt.Errorf("配置版本号不能为负数（收到 %d）", c.Version)
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("非法日志级别 %q（可选: debug | info | warn | error）", c.LogLevel)
	}
	if strings.TrimSpace(c.DefaultMode) != "" {
		if _, err := registry.ParseMode(c.DefaultMode); err != nil {
			return err
		}
	}
	if strings.TrimSpace(c.DefaultStrategy) != "" {
		if _, err := registry.ParseStrategy(c.DefaultStrategy); err != nil {
			return err
		}
	}
	if c.DefaultSources < 0 || c.DefaultMaxResults < 0 || c.DefaultMaxOutputChars < 0 {
		return fmt.Errorf("默认数值上限不能为负数")
	}
	for id := range c.Providers {
		if err := protocol.ValidatePluginID(id); err != nil {
			return err
		}
	}
	return nil
}

// UpdateRequest describes a partial write against the portable configuration.
type UpdateRequest struct {
	ExpectedVersion       *int
	DryRun                bool
	LogLevel              *string
	Note                  *string
	RegistrySource        *string
	DefaultMode           *string
	DefaultStrategy       *string
	DefaultSources        *int
	DefaultMaxResults     *int
	DefaultMaxOutputChars *int
	MutateProviders       func(map[string]ProviderSettings) error
}

// Store manages atomic, lock-serialized reads and writes in a resolved portable data dir.
type Store struct {
	dir datadir.Resolved
}

// New creates a portable config store bound to dir.
func New(dir datadir.Resolved) *Store {
	return &Store{dir: dir}
}

// Load reads config.json, filling read-old-write-new defaults for newly added search fields.
func (s *Store) Load() (Config, error) {
	raw, err := os.ReadFile(s.dir.ConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultConfig(), nil
		}
		return Config{}, exitcode.ConfigErr("CONFIG_READ_FAILED", fmt.Sprintf("读取配置文件失败: %v", err), err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, exitcode.ConfigErr("CONFIG_CORRUPT", fmt.Sprintf("配置文件 JSON 损坏（拒绝静默回退默认值）: %v", err), err)
	}
	applyReadDefaults(&cfg)
	if err := cfg.Validate(); err != nil {
		return Config{}, exitcode.ConfigErr("CONFIG_INVALID", err.Error(), err)
	}
	return cfg, nil
}

func applyReadDefaults(cfg *Config) {
	if cfg.RegistrySource == "" {
		cfg.RegistrySource = identity.DefaultRegistrySource
	}
	if cfg.DefaultMode == "" {
		cfg.DefaultMode = string(registry.ModeAuto)
	}
	if cfg.DefaultSources == 0 {
		cfg.DefaultSources = DefaultSources
	}
	if cfg.DefaultMaxResults == 0 {
		cfg.DefaultMaxResults = DefaultMaxResults
	}
	if cfg.DefaultMaxOutputChars == 0 {
		cfg.DefaultMaxOutputChars = DefaultMaxOutputChars
	}
	if cfg.Providers == nil {
		cfg.Providers = map[string]ProviderSettings{}
	}
}

// Update applies req with optional optimistic-lock CAS and dry-run validation.
func (s *Store) Update(req UpdateRequest) (Config, error) {
	if req.DryRun {
		cur, err := s.Load()
		if err != nil {
			return Config{}, err
		}
		return applyUpdate(cur, req)
	}

	var saved Config
	err := s.dir.WithWriteLock(func() error {
		cur, err := s.Load()
		if err != nil {
			return err
		}
		next, err := applyUpdate(cur, req)
		if err != nil {
			return err
		}
		if err := s.saveLocked(next); err != nil {
			return err
		}
		saved = next
		return nil
	})
	return saved, err
}

// Reset restores default field values while incrementing the optimistic-lock version.
func (s *Store) Reset(expectedVersion *int, dryRun bool) (Config, error) {
	def := DefaultConfig()
	return s.Update(UpdateRequest{
		ExpectedVersion:       expectedVersion,
		DryRun:                dryRun,
		LogLevel:              &def.LogLevel,
		Note:                  &def.Note,
		RegistrySource:        &def.RegistrySource,
		DefaultMode:           &def.DefaultMode,
		DefaultStrategy:       &def.DefaultStrategy,
		DefaultSources:        &def.DefaultSources,
		DefaultMaxResults:     &def.DefaultMaxResults,
		DefaultMaxOutputChars: &def.DefaultMaxOutputChars,
		MutateProviders: func(m map[string]ProviderSettings) error {
			for k := range m {
				delete(m, k)
			}
			return nil
		},
	})
}

func applyUpdate(cur Config, req UpdateRequest) (Config, error) {
	if req.ExpectedVersion != nil && *req.ExpectedVersion != cur.Version {
		return Config{}, exitcode.ConflictErr(
			"VERSION_CONFLICT",
			fmt.Sprintf("配置版本冲突：期望版本 %d，当前实际版本 %d", *req.ExpectedVersion, cur.Version),
		).WithDetail("expectedVersion", *req.ExpectedVersion).WithDetail("actualVersion", cur.Version)
	}
	next := cur
	next.Providers = cloneProviders(cur.Providers)
	applyScalarUpdates(&next, req)
	if req.MutateProviders != nil {
		if err := req.MutateProviders(next.Providers); err != nil {
			return Config{}, err
		}
	}
	if err := next.Validate(); err != nil {
		return Config{}, exitcode.InvalidArg(err.Error())
	}
	next.Version = cur.Version + 1
	return next, nil
}

func applyScalarUpdates(next *Config, req UpdateRequest) {
	if req.LogLevel != nil {
		next.LogLevel = strings.ToLower(strings.TrimSpace(*req.LogLevel))
	}
	if req.Note != nil {
		next.Note = *req.Note
	}
	if req.RegistrySource != nil {
		next.RegistrySource = strings.TrimSpace(*req.RegistrySource)
	}
	if req.DefaultMode != nil {
		next.DefaultMode = strings.ToLower(strings.TrimSpace(*req.DefaultMode))
	}
	if req.DefaultStrategy != nil {
		next.DefaultStrategy = strings.ToLower(strings.TrimSpace(*req.DefaultStrategy))
	}
	if req.DefaultSources != nil {
		next.DefaultSources = *req.DefaultSources
	}
	if req.DefaultMaxResults != nil {
		next.DefaultMaxResults = *req.DefaultMaxResults
	}
	if req.DefaultMaxOutputChars != nil {
		next.DefaultMaxOutputChars = *req.DefaultMaxOutputChars
	}
}

func cloneProviders(src map[string]ProviderSettings) map[string]ProviderSettings {
	dst := make(map[string]ProviderSettings, len(src))
	for k, v := range src {
		cp := v
		if v.Enabled != nil {
			b := *v.Enabled
			cp.Enabled = &b
		}
		if len(v.APIKeys) > 0 {
			cp.APIKeys = append([]string(nil), v.APIKeys...)
		}
		if len(v.Extra) > 0 {
			cp.Extra = make(map[string]any, len(v.Extra))
			for ek, ev := range v.Extra {
				cp.Extra[ek] = ev
			}
		}
		dst[k] = cp
	}
	return dst
}

func (s *Store) saveLocked(cfg Config) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return exitcode.InternalErr("序列化配置失败", err)
	}
	raw = append(raw, '\n')
	return s.dir.AtomicWrite(identity.ConfigFileName, raw, 0o600)
}
