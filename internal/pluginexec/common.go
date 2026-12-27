package pluginexec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"eucli-search/internal/protocol"
)

const (
	defaultExecTimeout    = 15 * time.Second
	defaultProbeTimeout   = 5 * time.Second
	defaultMaxResponseLen = 4 * 1024 * 1024
)

// Executor runs a single search, extract, or health operation against one provider plugin.
type Executor interface {
	Manifest() protocol.Manifest
	Execute(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error)
	Probe(ctx context.Context, timeout time.Duration) error
}

// AsProviderError extracts a structured *protocol.ProviderError from err when present.
func AsProviderError(err error) *protocol.ProviderError {
	if err == nil {
		return nil
	}
	var pe *protocol.ProviderError
	if errors.As(err, &pe) {
		return pe
	}
	return nil
}

func parseRetryAfterSeconds(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	if sec, err := strconv.Atoi(trimmed); err == nil && sec > 0 {
		return sec
	}
	if t, err := time.Parse(time.RFC1123, trimmed); err == nil {
		diff := int(time.Until(t).Seconds())
		if diff > 0 {
			return diff
		}
	}
	return 0
}

func classifyHTTPStatus(statusCode int, respSpec protocol.ResponseSpec) string {
	if containsInt(respSpec.AuthStatusCodes, statusCode) || statusCode == 401 || statusCode == 403 {
		return protocol.ErrCatAuth
	}
	if containsInt(respSpec.QuotaStatusCodes, statusCode) || statusCode == 402 {
		return protocol.ErrCatQuota
	}
	if containsInt(respSpec.RateLimitStatusCodes, statusCode) || statusCode == 429 {
		return protocol.ErrCatRateLimit
	}
	if statusCode >= 400 && statusCode < 500 {
		return protocol.ErrCatInvalid
	}
	return protocol.ErrCatUpstream
}

func containsInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func resolveBudget(ctx context.Context, timeoutMs int64) (context.Context, context.CancelFunc) {
	budget := defaultExecTimeout
	if timeoutMs > 0 {
		budget = time.Duration(timeoutMs) * time.Millisecond
	}
	return context.WithTimeout(ctx, budget)
}

func summarizeBody(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	runes := []rune(text)
	if len(runes) > 300 {
		return string(runes[:300]) + "..."
	}
	if text == "" {
		return "empty response body"
	}
	return text
}

func ensureAbsoluteBase(base string) (string, error) {
	clean := strings.TrimRight(strings.TrimSpace(base), "/")
	if clean == "" || (!strings.HasPrefix(clean, "http://") && !strings.HasPrefix(clean, "https://")) {
		return "", fmt.Errorf("无效 baseUrl %q（必须为 http:// 或 https:// 绝对地址）", base)
	}
	return clean, nil
}
