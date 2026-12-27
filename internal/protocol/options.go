package protocol

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// OptionType constants define supported schema types for plugin-specific options.
const (
	OptionTypeString = "string"
	OptionTypeInt    = "int"
	OptionTypeBool   = "bool"
	OptionTypeEnum   = "enum"
)

// OptionScope constants define where a plugin-specific option may be passed.
const (
	OptionScopeRequest = "request"
	OptionScopeConfig  = "config"
	OptionScopeBoth    = "both"
)

var optionNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// OptionSpec is the uniform machine-readable schema for one plugin-specific option.
// The host CLI renders identical parameter help tables from this schema and uses it for pre-flight validation.
type OptionSpec struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Scope       string   `json:"scope,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     string   `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Description string   `json:"description"`
	Example     string   `json:"example,omitempty"`
}

// EffectiveScope returns the normalized scope ("request" when omitted).
func (o OptionSpec) EffectiveScope() string {
	s := strings.ToLower(strings.TrimSpace(o.Scope))
	if s == "" {
		return OptionScopeRequest
	}
	return s
}

// AllowsRequest reports whether the option may be passed per request via --option.
func (o OptionSpec) AllowsRequest() bool {
	s := o.EffectiveScope()
	return s == OptionScopeRequest || s == OptionScopeBoth
}

// AllowsConfig reports whether the option may be persisted via config provider-set --option.
func (o OptionSpec) AllowsConfig() bool {
	s := o.EffectiveScope()
	return s == OptionScopeConfig || s == OptionScopeBoth
}

// ValidateOptions validates all declared OptionSpecs on a plugin manifest.
func ValidateOptions(pluginID string, opts []OptionSpec) error {
	seen := make(map[string]struct{}, len(opts))
	for _, opt := range opts {
		if err := validateSingleOption(pluginID, opt, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleOption(pluginID string, opt OptionSpec, seen map[string]struct{}) error {
	name := strings.TrimSpace(opt.Name)
	if !optionNamePattern.MatchString(name) {
		return fmt.Errorf("插件 %q 选项名 %q 非法（须匹配 ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$）", pluginID, opt.Name)
	}
	if _, dup := seen[name]; dup {
		return fmt.Errorf("插件 %q 重复声明选项 %q", pluginID, name)
	}
	seen[name] = struct{}{}

	if strings.TrimSpace(opt.Description) == "" {
		return fmt.Errorf("插件 %q 选项 %q 缺少 description 说明", pluginID, name)
	}
	if err := validateOptionTypeAndEnum(pluginID, name, opt); err != nil {
		return err
	}
	switch opt.EffectiveScope() {
	case OptionScopeRequest, OptionScopeConfig, OptionScopeBoth:
		return nil
	default:
		return fmt.Errorf("插件 %q 选项 %q 声明了非法 scope %q（可选: request | config | both）", pluginID, name, opt.Scope)
	}
}

func validateOptionTypeAndEnum(pluginID, name string, opt OptionSpec) error {
	switch strings.ToLower(strings.TrimSpace(opt.Type)) {
	case OptionTypeString, OptionTypeInt, OptionTypeBool:
		return nil
	case OptionTypeEnum:
		if len(opt.Enum) == 0 {
			return fmt.Errorf("插件 %q 的枚举选项 %q 必须提供非空 enum 列表", pluginID, name)
		}
		for _, v := range opt.Enum {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("插件 %q 的枚举选项 %q 包含空枚举项", pluginID, name)
			}
		}
		return nil
	default:
		return fmt.Errorf("插件 %q 选项 %q 使用了非法类型 %q（可选: string | int | bool | enum）", pluginID, name, opt.Type)
	}
}

// ResolveRequestOptions filters raw request options for one provider manifest:
//   - Unscoped keys ("k") apply to the provider (coerced/validated if declared).
//   - Scoped keys ("<id>.<k>") apply ONLY to provider <id>, strip the prefix, and override unscoped "k".
//   - Scoped keys targeting other providers ("<other>.<k>") are never forwarded.
func ResolveRequestOptions(m Manifest, raw map[string]any) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	specByName := indexOptions(m.Options)
	out := map[string]any{}

	// Pass 1: unscoped options.
	for k, v := range raw {
		if strings.Contains(k, ".") {
			continue
		}
		coerced, ok, err := coerceIfDeclared(m.ID, k, v, specByName, true)
		if err != nil {
			return nil, err
		}
		if ok {
			out[k] = coerced
		}
	}

	// Pass 2: scoped options matching this provider (always override unscoped).
	for k, v := range raw {
		prefix, optName, isScoped := strings.Cut(k, ".")
		if !isScoped || !strings.EqualFold(strings.TrimSpace(prefix), m.ID) {
			continue
		}
		coerced, err := validateScopedValue(m, optName, v, specByName)
		if err != nil {
			return nil, err
		}
		out[optName] = coerced
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ValidateScopedOptionsForProviders performs fail-fast pre-flight validation of CLI --option
// arguments across all installed provider manifests before any upstream network request runs.
func ValidateScopedOptionsForProviders(manifests []Manifest, raw map[string]any) error {
	if len(raw) == 0 {
		return nil
	}
	byID := make(map[string]Manifest, len(manifests))
	for _, m := range manifests {
		byID[strings.ToLower(m.ID)] = m
	}

	for k, v := range raw {
		if prefix, optName, isScoped := strings.Cut(k, "."); isScoped {
			target := strings.ToLower(strings.TrimSpace(prefix))
			m, exists := byID[target]
			if !exists {
				return fmt.Errorf("定向选项 %q 指定的插件 %q 未安装或已停用", k, target)
			}
			if _, err := validateScopedValue(m, optName, v, indexOptions(m.Options)); err != nil {
				return err
			}
			continue
		}
		for _, m := range manifests {
			specByName := indexOptions(m.Options)
			if _, _, err := coerceIfDeclared(m.ID, k, v, specByName, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateConfigOptions validates and coerces persistent provider options for config provider-set.
func ValidateConfigOptions(m Manifest, raw map[string]any) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	specByName := indexOptions(m.Options)
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		optName := strings.TrimSpace(k)
		if len(specByName) == 0 {
			out[optName] = v
			continue
		}
		spec, ok := specByName[optName]
		if !ok {
			return nil, fmt.Errorf("插件 %q 未声明配置选项 %q（运行 esearch plugin help %s 查看可用选项）", m.ID, optName, m.ID)
		}
		if !spec.AllowsConfig() {
			return nil, fmt.Errorf("插件 %q 选项 %q 仅支持单次请求传入（--option %s.%s=<值>），不支持持久化配置", m.ID, optName, m.ID, optName)
		}
		coerced, err := coerceOptionValue(m.ID, spec, v)
		if err != nil {
			return nil, err
		}
		out[optName] = coerced
	}
	return out, nil
}

func validateScopedValue(m Manifest, optName string, val any, specByName map[string]OptionSpec) (any, error) {
	clean := strings.TrimSpace(optName)
	if clean == "" {
		return nil, fmt.Errorf("插件 %q 的定向选项名不能为空", m.ID)
	}
	if len(specByName) == 0 {
		return val, nil
	}
	spec, ok := specByName[clean]
	if !ok {
		return nil, fmt.Errorf("插件 %q 未声明选项 %q（可选: %s；运行 esearch plugin help %s 查看详情）",
			m.ID, clean, formatOptionNames(m.Options), m.ID)
	}
	if !spec.AllowsRequest() {
		return nil, fmt.Errorf("插件 %q 选项 %q 属于持久化配置项，请通过 esearch config provider-set %s --option %s=<值> 设置",
			m.ID, clean, m.ID, clean)
	}
	return coerceOptionValue(m.ID, spec, val)
}

func coerceIfDeclared(pluginID, key string, val any, specByName map[string]OptionSpec, forRequest bool) (any, bool, error) {
	spec, declared := specByName[key]
	if !declared {
		return val, true, nil
	}
	if forRequest && !spec.AllowsRequest() {
		return nil, false, nil
	}
	coerced, err := coerceOptionValue(pluginID, spec, val)
	if err != nil {
		return nil, false, err
	}
	return coerced, true, nil
}

func coerceOptionValue(pluginID string, spec OptionSpec, raw any) (any, error) {
	strVal := strings.TrimSpace(fmt.Sprint(raw))
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case OptionTypeString:
		return strVal, nil
	case OptionTypeInt:
		n, err := strconv.Atoi(strVal)
		if err != nil {
			return nil, fmt.Errorf("插件 %q 选项 %q 需要整数，收到 %q", pluginID, spec.Name, strVal)
		}
		return n, nil
	case OptionTypeBool:
		b, err := strconv.ParseBool(strVal)
		if err != nil {
			return nil, fmt.Errorf("插件 %q 选项 %q 需要布尔值（true/false），收到 %q", pluginID, spec.Name, strVal)
		}
		return b, nil
	case OptionTypeEnum:
		for _, allowed := range spec.Enum {
			if strVal == allowed {
				return strVal, nil
			}
		}
		return nil, fmt.Errorf("插件 %q 选项 %q 取值 %q 非法（可选: %s）", pluginID, spec.Name, strVal, strings.Join(spec.Enum, " | "))
	default:
		return strVal, nil
	}
}

func indexOptions(opts []OptionSpec) map[string]OptionSpec {
	out := make(map[string]OptionSpec, len(opts))
	for _, o := range opts {
		out[strings.TrimSpace(o.Name)] = o
	}
	return out
}

func formatOptionNames(opts []OptionSpec) string {
	names := make([]string, 0, len(opts))
	for _, o := range opts {
		names = append(names, o.Name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "无"
	}
	return strings.Join(names, ", ")
}

type flagMappingRule struct {
	flag   string
	tokens []string
}

var standardFlagMappings = []flagMappingRule{
	{"-n/--max-results", []string{"$maxResults", "{maxResults}"}},
	{"--time-range", []string{"{timeRange}"}},
	{"--start-date", []string{"{startDate}"}},
	{"--end-date", []string{"{endDate}"}},
	{"--lang", []string{"{language}"}},
	{"--zone", []string{"{zone}"}},
	{"--country", []string{"{country}"}},
	{"--domain", []string{"{domain}"}},
	{"--tag", []string{"{tag}"}},
	{"--search-depth", []string{"{searchDepth}"}},
	{"--topic", []string{"{topic}"}},
	{"--include-content", []string{"$includeContent", "{includeContent}"}},
	{"--include-answer", []string{"$includeAnswer", "{includeAnswer}"}},
}

// SupportedStandardFlags derives the canonical CLI search flags honored by a plugin
// directly from its authoritative declarative spec (or manifest for executable plugins).
func SupportedStandardFlags(m Manifest, spec *DeclarativeSpec) []string {
	if m.Kind != KindDeclarative || spec == nil {
		flags := []string{}
		if m.HasCapability(CapSearch) {
			flags = append(flags, "-n/--max-results")
		}
		return flags
	}
	tokens := collectSpecStrings(spec)
	flags := make([]string, 0, len(standardFlagMappings))
	for _, rule := range standardFlagMappings {
		if matchesAnyToken(tokens, rule.tokens) {
			flags = append(flags, rule.flag)
		}
	}
	return flags
}

func collectSpecStrings(spec *DeclarativeSpec) []string {
	var out []string
	for _, v := range spec.Headers {
		out = append(out, v)
	}
	for _, op := range spec.Operations {
		out = append(out, op.Path)
		for _, v := range op.Headers {
			out = append(out, v)
		}
		for _, qp := range op.QueryParams {
			out = append(out, qp.Value)
		}
		collectAnyStringValues(op.BodyTemplate, &out)
		for _, ov := range op.ModeOverrides {
			out = append(out, ov.Path)
			for _, qp := range ov.QueryParams {
				out = append(out, qp.Value)
			}
			collectAnyStringValues(ov.BodyFields, &out)
		}
	}
	return out
}

func collectAnyStringValues(raw any, out *[]string) {
	switch typed := raw.(type) {
	case string:
		*out = append(*out, typed)
	case map[string]any:
		for _, v := range typed {
			collectAnyStringValues(v, out)
		}
	case []any:
		for _, elem := range typed {
			collectAnyStringValues(elem, out)
		}
	}
}

func matchesAnyToken(haystack, needles []string) bool {
	for _, h := range haystack {
		for _, n := range needles {
			if strings.Contains(h, n) {
				return true
			}
		}
	}
	return false
}
