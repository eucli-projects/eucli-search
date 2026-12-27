package protocol

import (
	"fmt"
	"runtime"
	"strings"
)

// AuthSpec describes how a provider plugin accepts credentials.
type AuthSpec struct {
	Required       bool     `json:"required"`
	AllowAnonymous bool     `json:"allowAnonymous"`
	EnvVars        []string `json:"envVars,omitempty"`
	ConfigKey      string   `json:"configKey,omitempty"`
}

// LimitsSpec declares safe result count boundaries for a provider plugin.
type LimitsSpec struct {
	DefaultMaxResults int `json:"defaultMaxResults"`
	MaxResults        int `json:"maxResults"`
}

// BinaryTarget binds a target OS/Arch pair to a relative binary path inside an executable plugin package.
type BinaryTarget struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	Path   string `json:"path"`
}

// Manifest is the authoritative plugin descriptor stored in manifest.json.
type Manifest struct {
	ProtocolVersion  int                    `json:"protocolVersion"`
	ID               string                 `json:"id"`
	Name             string                 `json:"name"`
	Description      string                 `json:"description"`
	Version          string                 `json:"version"`
	Kind             string                 `json:"kind"`
	Capabilities     []string               `json:"capabilities"`
	Modes            []string               `json:"modes"`
	CLICompatibility Compatibility          `json:"cliCompatibility,omitempty"`
	Auth             AuthSpec               `json:"auth"`
	Limits           LimitsSpec             `json:"limits"`
	CostHintUSD      *float64               `json:"costHintUsd,omitempty"`
	ConfigDefaults   map[string]any         `json:"configDefaults,omitempty"`
	Options          []OptionSpec           `json:"options,omitempty"`
	Guide            string                 `json:"guide,omitempty"`
	Binaries         []BinaryTarget         `json:"binaries,omitempty"`
	StopTimeoutMs    int                    `json:"stopTimeoutMs,omitempty"`
	Extra            map[string]interface{} `json:"-"`
}

// Validate enforces all protocol v1 invariants on a plugin manifest.
func (m Manifest) Validate() error {
	if m.ProtocolVersion != VersionV1 {
		return fmt.Errorf("不支持的插件协议版本 %d（当前仅支持 %d）", m.ProtocolVersion, VersionV1)
	}
	if err := ValidatePluginID(m.ID); err != nil {
		return err
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("插件 %q 缺少 name", m.ID)
	}
	if _, err := ParseSemVer(m.Version); err != nil {
		return fmt.Errorf("插件 %q 版本无效: %w", m.ID, err)
	}
	if err := validateCapabilities(m.ID, m.Capabilities); err != nil {
		return err
	}
	if len(m.Modes) == 0 {
		return fmt.Errorf("插件 %q 至少需要声明一个支持的搜索模式", m.ID)
	}
	if m.Limits.MaxResults <= 0 {
		return fmt.Errorf("插件 %q 的 limits.maxResults 必须大于 0", m.ID)
	}
	if m.Limits.DefaultMaxResults <= 0 || m.Limits.DefaultMaxResults > m.Limits.MaxResults {
		return fmt.Errorf("插件 %q 的 limits.defaultMaxResults 必须位于 1..%d", m.ID, m.Limits.MaxResults)
	}
	if err := ValidateOptions(m.ID, m.Options); err != nil {
		return err
	}
	if strings.TrimSpace(m.Guide) != "" {
		if err := ValidateSafeRelativePath(m.Guide); err != nil {
			return fmt.Errorf("插件 %q 的 guide 路径非法: %w", m.ID, err)
		}
	}
	return validateKindSpecific(m)
}

func validateCapabilities(id string, caps []string) error {
	if len(caps) == 0 {
		return fmt.Errorf("插件 %q 至少需要声明一项 capability（search 或 extract）", id)
	}
	for _, capName := range caps {
		if capName != CapSearch && capName != CapExtract {
			return fmt.Errorf("插件 %q 声明了未知 capability %q", id, capName)
		}
	}
	return nil
}

func validateKindSpecific(m Manifest) error {
	switch m.Kind {
	case KindDeclarative:
		if len(m.Binaries) > 0 {
			return fmt.Errorf("声明式插件 %q 禁止声明 binaries", m.ID)
		}
		return nil
	case KindExecutable:
		if len(m.Binaries) == 0 {
			return fmt.Errorf("可执行插件 %q 必须声明至少一个平台二进制 binaries", m.ID)
		}
		if m.StopTimeoutMs <= 0 {
			return fmt.Errorf("可执行插件 %q 必须声明 stopTimeoutMs > 0", m.ID)
		}
		for _, b := range m.Binaries {
			if strings.TrimSpace(b.GOOS) == "" || strings.TrimSpace(b.GOARCH) == "" {
				return fmt.Errorf("可执行插件 %q 的 binary 项缺少 goos 或 goarch", m.ID)
			}
			if err := ValidateSafeRelativePath(b.Path); err != nil {
				return fmt.Errorf("可执行插件 %q 的 binary 路径非法: %w", m.ID, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("插件 %q 声明了非法 kind %q（仅允许 declarative | executable）", m.ID, m.Kind)
	}
}

// HasCapability reports whether the manifest declares capName.
func (m Manifest) HasCapability(capName string) bool {
	for _, c := range m.Capabilities {
		if c == capName {
			return true
		}
	}
	return false
}

// SupportsMode reports whether the manifest serves modeName.
func (m Manifest) SupportsMode(modeName string) bool {
	for _, mode := range m.Modes {
		if strings.EqualFold(mode, modeName) {
			return true
		}
	}
	return false
}

// BinaryForCurrentPlatform selects the binary target matching runtime.GOOS/GOARCH.
func (m Manifest) BinaryForCurrentPlatform() (BinaryTarget, bool) {
	return m.BinaryFor(runtime.GOOS, runtime.GOARCH)
}

// BinaryFor selects the binary target matching goos/goarch.
func (m Manifest) BinaryFor(goos, goarch string) (BinaryTarget, bool) {
	for _, b := range m.Binaries {
		if b.GOOS == goos && b.GOARCH == goarch {
			return b, true
		}
	}
	return BinaryTarget{}, false
}
