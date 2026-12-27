package protocol

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	VersionV1 = 1

	KindDeclarative = "declarative"
	KindExecutable  = "executable"

	CapSearch  = "search"
	CapExtract = "extract"

	ErrCatAuth      = "auth"
	ErrCatRateLimit = "rate_limit"
	ErrCatQuota     = "quota"
	ErrCatInvalid   = "invalid"
	ErrCatTimeout   = "timeout"
	ErrCatUpstream  = "upstream"
	ErrCatProtocol  = "protocol"
)

var (
	pluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	semverRe   = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	sha256Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// SemVer represents a strict 3-segment semantic version (Major.Minor.Patch).
type SemVer struct {
	Major int
	Minor int
	Patch int
}

// ParseSemVer parses a strict 3-segment semver string.
func ParseSemVer(raw string) (SemVer, error) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return SemVer{}, fmt.Errorf("非法三段式语义化版本号 %q", raw)
	}
	maj, _ := strconv.Atoi(m[1])
	minV, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	return SemVer{Major: maj, Minor: minV, Patch: pat}, nil
}

// Compare returns -1 if v < other, 0 if equal, +1 if v > other.
func (v SemVer) Compare(other SemVer) int {
	if v.Major != other.Major {
		return cmpInt(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return cmpInt(v.Minor, other.Minor)
	}
	return cmpInt(v.Patch, other.Patch)
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// Compatibility constrains the CLI version range a plugin supports.
type Compatibility struct {
	MinimumVersion          string `json:"minimumVersion,omitempty"`
	MaximumVersionExclusive string `json:"maximumVersionExclusive,omitempty"`
}

// Check verifies whether hostVersion satisfies the declared version range.
func (c Compatibility) Check(hostVersion string) error {
	if strings.TrimSpace(c.MinimumVersion) == "" && strings.TrimSpace(c.MaximumVersionExclusive) == "" {
		return nil
	}
	host, err := ParseSemVer(hostVersion)
	if err != nil {
		return fmt.Errorf("宿主版本号非法: %w", err)
	}
	if strings.TrimSpace(c.MinimumVersion) != "" {
		minV, err := ParseSemVer(c.MinimumVersion)
		if err != nil {
			return fmt.Errorf("插件最低兼容版本非法: %w", err)
		}
		if host.Compare(minV) < 0 {
			return fmt.Errorf("当前 CLI 版本 %s 低于插件要求的最低版本 %s", hostVersion, c.MinimumVersion)
		}
	}
	if strings.TrimSpace(c.MaximumVersionExclusive) != "" {
		maxV, err := ParseSemVer(c.MaximumVersionExclusive)
		if err != nil {
			return fmt.Errorf("插件最高兼容版本非法: %w", err)
		}
		if host.Compare(maxV) >= 0 {
			return fmt.Errorf("当前 CLI 版本 %s 超出插件兼容上限 <%s", hostVersion, c.MaximumVersionExclusive)
		}
	}
	return nil
}

// ValidatePluginID enforces safe, portable plugin identifiers with zero path traversal risk.
func ValidatePluginID(id string) error {
	if !pluginIDRe.MatchString(id) {
		return fmt.Errorf("非法插件标识 %q（仅允许小写字母、数字、-、_，长度 1..64）", id)
	}
	return nil
}

// ValidateSafeRelativePath rejects absolute paths, backslashes, and parent-dir traversal.
func ValidateSafeRelativePath(rel string) error {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" {
		return fmt.Errorf("相对路径不能为空")
	}
	if strings.Contains(trimmed, "\\") || strings.HasPrefix(trimmed, "/") {
		return fmt.Errorf("路径 %q 必须使用正斜杠相对路径", rel)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return fmt.Errorf("路径 %q 存在越界或路径穿越风险", rel)
	}
	return nil
}

// ValidateSHA256 checks a lowercase 64-hex SHA-256 digest.
func ValidateSHA256(sum string) error {
	if !sha256Re.MatchString(strings.ToLower(strings.TrimSpace(sum))) {
		return fmt.Errorf("非法 SHA-256 校验值 %q", sum)
	}
	return nil
}
