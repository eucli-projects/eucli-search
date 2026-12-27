package dispatch

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"eucli-search/internal/protocol"
	"eucli-search/internal/registry"
)

const (
	// DefaultRaceFanout defines the default parallel provider count for race mode.
	DefaultRaceFanout = 2
)

var strategyNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Profile defines one user-authored named dispatch strategy preset stored in config.json.
type Profile struct {
	Description string   `json:"description,omitempty"`
	Strategy    string   `json:"strategy"`
	Providers   []string `json:"providers,omitempty"`
	Strict      bool     `json:"strict,omitempty"`
	Sources     int      `json:"sources,omitempty"`
}

// ValidateName enforces clean lowercase slug rules and prevents collision with built-in algorithms.
func ValidateName(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("策略名称不能为空")
	}
	if !strategyNameRe.MatchString(trimmed) {
		return fmt.Errorf("非法策略名称 %q（仅允许小写字母、数字、连字符和下划线，且须以字母或数字开头，最长 64 字符）", raw)
	}
	if registry.IsBuiltinStrategy(trimmed) {
		return fmt.Errorf("策略名称 %q 与内置调度算法重名，请更换其他名称", trimmed)
	}
	return nil
}

// Validate checks internal invariants of one strategy profile.
func (p Profile) Validate() error {
	alg := strings.ToLower(strings.TrimSpace(p.Strategy))
	if alg == "" || !registry.IsBuiltinStrategy(alg) {
		return fmt.Errorf("策略算法 %q 非法（可选: fused | chain | race | round-robin | single）", p.Strategy)
	}
	if p.Sources < 0 {
		return fmt.Errorf("策略并发源数 sources 不能为负数（收到 %d）", p.Sources)
	}
	seen := make(map[string]struct{}, len(p.Providers))
	for _, rawID := range p.Providers {
		id := strings.ToLower(strings.TrimSpace(rawID))
		if err := protocol.ValidatePluginID(id); err != nil {
			return fmt.Errorf("策略供应商列表含非法 ID %q: %w", rawID, err)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("策略供应商列表存在重复项 %q", id)
		}
		seen[id] = struct{}{}
	}
	if p.Strict && len(p.Providers) == 0 {
		return fmt.Errorf("开启 strict（严格白名单）时必须指定至少 1 个 providers 供应商 ID")
	}
	return nil
}

// Normalized returns a clean canonical copy of the profile.
func (p Profile) Normalized() Profile {
	out := Profile{
		Description: strings.TrimSpace(p.Description),
		Strategy:    strings.ToLower(strings.TrimSpace(p.Strategy)),
		Strict:      p.Strict,
		Sources:     p.Sources,
	}
	if len(p.Providers) > 0 {
		out.Providers = make([]string, 0, len(p.Providers))
		for _, id := range p.Providers {
			if clean := strings.ToLower(strings.TrimSpace(id)); clean != "" {
				out.Providers = append(out.Providers, clean)
			}
		}
	}
	return out
}

// ResolveInput provides all deterministic inputs needed to resolve an effective dispatch plan.
type ResolveInput struct {
	RequestedStrategy string
	ResolvedMode      registry.Mode
	DefaultStrategy   string
	ModeStrategies    map[string]string
	Profiles          map[string]Profile
}

// Plan represents the resolved executable dispatch plan for one invocation.
type Plan struct {
	Algorithm          registry.MergeStrategy
	PresetName         string
	PreferredProviders []string
	Strict             bool
	Sources            int
	SourceLayer        string
}

// ResolvePlan deterministically selects the dispatch plan using four-tier precedence:
// CLI --strategy > mode binding > global defaultStrategy > mode authoritative default.
func ResolvePlan(in ResolveInput) (Plan, error) {
	if target := strings.ToLower(strings.TrimSpace(in.RequestedStrategy)); target != "" {
		return resolveTarget(target, "cli", in.Profiles)
	}
	if in.ModeStrategies != nil {
		if target := strings.ToLower(strings.TrimSpace(in.ModeStrategies[string(in.ResolvedMode)])); target != "" {
			return resolveTarget(target, "mode-binding", in.Profiles)
		}
	}
	if target := strings.ToLower(strings.TrimSpace(in.DefaultStrategy)); target != "" {
		return resolveTarget(target, "default", in.Profiles)
	}
	spec, ok := registry.Lookup(in.ResolvedMode)
	if !ok {
		return Plan{Algorithm: registry.StrategyFused, SourceLayer: "mode-default"}, nil
	}
	return Plan{Algorithm: spec.DefaultMerge, SourceLayer: "mode-default"}, nil
}

func resolveTarget(name, layer string, profiles map[string]Profile) (Plan, error) {
	if registry.IsBuiltinStrategy(name) {
		alg, err := registry.ParseStrategy(name)
		if err != nil {
			return Plan{}, err
		}
		return Plan{Algorithm: alg, SourceLayer: layer}, nil
	}
	prof, ok := profiles[name]
	if !ok {
		return Plan{}, fmt.Errorf("未找到调度策略 %q（既非内置算法，也未在配置中定义；运行 esearch strategy list 查看可用策略）", name)
	}
	alg, err := registry.ParseStrategy(prof.Strategy)
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		Algorithm:          alg,
		PresetName:         name,
		PreferredProviders: append([]string(nil), prof.Providers...),
		Strict:             prof.Strict,
		Sources:            prof.Sources,
		SourceLayer:        layer,
	}, nil
}

// OrderIDs orders available provider IDs according to preferred priority order and strictness.
func OrderIDs(available []string, preferred []string, strict bool) ([]string, []string) {
	availSet := make(map[string]bool, len(available))
	for _, id := range available {
		availSet[id] = true
	}

	used := make(map[string]bool, len(available))
	out := make([]string, 0, len(available))
	var warnings []string

	for _, raw := range preferred {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" || used[id] {
			continue
		}
		if !availSet[id] {
			warnings = append(warnings, fmt.Sprintf("策略首选供应商 %q 当前不可用（未安装、已停用、不支持该模式或缺少凭据），已跳过", id))
			continue
		}
		out = append(out, id)
		used[id] = true
	}

	if !strict {
		remaining := make([]string, 0, len(available)-len(out))
		for _, id := range available {
			if !used[id] {
				remaining = append(remaining, id)
			}
		}
		sort.Strings(remaining)
		out = append(out, remaining...)
	}
	return out, warnings
}

// RotateSlice returns a new slice rotated left by offset modulo len(items).
func RotateSlice[T any](items []T, offset int) []T {
	n := len(items)
	if n <= 1 {
		return append([]T(nil), items...)
	}
	shift := offset % n
	if shift < 0 {
		shift += n
	}
	if shift == 0 {
		return append([]T(nil), items...)
	}
	out := make([]T, 0, n)
	out = append(out, items[shift:]...)
	out = append(out, items[:shift]...)
	return out
}

// ScopeKey returns the bounded cursor key for one round-robin invocation scope.
func ScopeKey(presetName string, mode registry.Mode) string {
	if clean := strings.ToLower(strings.TrimSpace(presetName)); clean != "" {
		return "preset:" + clean
	}
	return "builtin:round-robin:" + string(mode)
}
