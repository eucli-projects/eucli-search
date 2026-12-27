package localfetch

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"eucli-search/internal/protocol"
)

const (
	defaultFetchTimeout  = 20 * time.Second
	defaultDialTimeout   = 8 * time.Second
	defaultMaxBodyBytes  = 4 * 1024 * 1024
	defaultMaxOutputRune = 20000
	spaThinThreshold     = 140
	userAgentHeader      = "eucli-search/0.1 (local-fetch)"
)

var (
	reTitleTag   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reNoiseBlock = regexp.MustCompile(`(?is)<(script|style|noscript|svg|iframe)[^>]*>.*?</(script|style|noscript|svg|iframe)>`)
	reBlockTag   = regexp.MustCompile(`(?i)</?(p|div|br|li|tr|h[1-6]|section|article|main|header|footer|pre|blockquote)[^>]*>`)
	reAnyTag     = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiBlank = regexp.MustCompile(`\n{3,}`)
	reSpaces     = regexp.MustCompile(`[ \t\r]+`)
)

// Request configures a single local page extraction call.
type Request struct {
	URL                 string
	Timeout             time.Duration
	MaxChars            int
	AllowPrivateNetwork bool
}

// Fetch performs a direct HTTP GET with SSRF private-network protection and HTML cleaning.
func Fetch(ctx context.Context, req Request) (protocol.ExtractDocument, error) {
	parsed, err := validateTargetURL(req.URL)
	if err != nil {
		return protocol.ExtractDocument{}, &protocol.ProviderError{
			Category: protocol.ErrCatInvalid,
			Code:     "INVALID_URL",
			Message:  err.Error(),
		}
	}
	if !req.AllowPrivateNetwork {
		if err := guardHostAddresses(ctx, parsed.Hostname()); err != nil {
			return protocol.ExtractDocument{}, &protocol.ProviderError{
				Category: protocol.ErrCatInvalid,
				Code:     "PRIVATE_NETWORK_BLOCKED",
				Message:  err.Error(),
			}
		}
	}

	budget := req.Timeout
	if budget <= 0 {
		budget = defaultFetchTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	client := buildHTTPClient(req.AllowPrivateNetwork)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return protocol.ExtractDocument{}, &protocol.ProviderError{
			Category: protocol.ErrCatInvalid,
			Message:  fmt.Sprintf("构造抓取请求失败: %v", err),
		}
	}
	httpReq.Header.Set("User-Agent", userAgentHeader)
	httpReq.Header.Set("Accept", "text/markdown, text/html, text/plain;q=0.9, */*;q=0.5")

	resp, err := client.Do(httpReq)
	if err != nil {
		cat := protocol.ErrCatUpstream
		if reqCtx.Err() != nil {
			cat = protocol.ErrCatTimeout
		}
		return protocol.ExtractDocument{}, &protocol.ProviderError{
			Category: cat,
			Message:  fmt.Sprintf("本地抓取失败: %v", err),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return protocol.ExtractDocument{}, &protocol.ProviderError{
			Category:   protocol.ErrCatUpstream,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("目标页面返回 HTTP %d", resp.StatusCode),
		}
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, defaultMaxBodyBytes))
	if err != nil {
		return protocol.ExtractDocument{}, &protocol.ProviderError{
			Category: protocol.ErrCatUpstream,
			Message:  fmt.Sprintf("读取页面内容失败: %v", err),
		}
	}

	contentType := resp.Header.Get("Content-Type")
	rawText := string(rawBytes)
	title, cleaned, spaShell := extractText(rawText, contentType)

	maxChars := req.MaxChars
	if maxChars <= 0 {
		maxChars = defaultMaxOutputRune
	}
	finalText, truncated := truncateRunes(cleaned, maxChars)

	return protocol.ExtractDocument{
		URL:         resp.Request.URL.String(),
		Title:       title,
		Content:     finalText,
		ContentType: contentType,
		Truncated:   truncated,
		SPAShell:    spaShell,
	}, nil
}

func validateTargetURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("无效 URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("仅支持 http/https URL，收到 %q", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("URL 缺少主机名: %q", raw)
	}
	return u, nil
}

func buildHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: defaultDialTimeout}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("重定向次数超过上限（6 次）")
			}
			if !allowPrivate {
				return guardHostAddresses(req.Context(), req.URL.Hostname())
			}
			return nil
		},
	}
}

func guardHostAddresses(ctx context.Context, host string) error {
	if err := guardLiteralHost(host); err != nil {
		return err
	}
	clean := strings.TrimSpace(strings.ToLower(host))
	if _, err := netip.ParseAddr(clean); err == nil {
		return nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", clean)
	if err != nil {
		return fmt.Errorf("无法解析主机 %q: %w", host, err)
	}
	for _, ip := range ips {
		if err := guardResolvedIP(host, ip.String()); err != nil {
			return err
		}
	}
	return nil
}

func guardLiteralHost(host string) error {
	clean := strings.TrimRight(strings.TrimSpace(strings.ToLower(host)), ".")
	if clean == "" {
		return fmt.Errorf("主机名不能为空")
	}
	if addr, err := netip.ParseAddr(clean); err == nil {
		if isBlockedLiteralIP(addr) {
			return fmt.Errorf("默认拦截私有/保留网段地址 %q（如需访问请显式传入 --allow-private-network）", host)
		}
		return nil
	}
	if clean == "localhost" || strings.HasSuffix(clean, ".localhost") ||
		strings.HasSuffix(clean, ".local") || strings.HasSuffix(clean, ".internal") ||
		strings.HasSuffix(clean, ".lan") || !strings.Contains(clean, ".") {
		return fmt.Errorf("默认拦截本机或内网域名 %q（如需访问请显式传入 --allow-private-network）", host)
	}
	return nil
}

func guardResolvedIP(host, rawIP string) error {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return fmt.Errorf("无法解析 IP %q: %w", rawIP, err)
	}
	u := addr.Unmap()
	if u.IsLoopback() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsUnspecified() || u.IsMulticast() {
		return fmt.Errorf("主机 %q 解析到高危本机/链路本地地址 %s，已由私有网络守卫拦截", host, u.String())
	}
	return nil
}

func isBlockedLiteralIP(ip netip.Addr) bool {
	u := ip.Unmap()
	return u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsUnspecified() || u.IsMulticast()
}

func extractText(raw, contentType string) (string, string, bool) {
	lowerCT := strings.ToLower(contentType)
	isHTML := strings.Contains(lowerCT, "html") || strings.Contains(strings.ToLower(raw[:minInt(len(raw), 512)]), "<html")
	if !isHTML {
		return "", strings.TrimSpace(raw), false
	}
	title := ""
	if m := reTitleTag.FindStringSubmatch(raw); len(m) == 2 {
		title = strings.TrimSpace(html.UnescapeString(reAnyTag.ReplaceAllString(m[1], "")))
	}
	hasScriptOrRoot := strings.Contains(strings.ToLower(raw), "<script") &&
		(strings.Contains(raw, `id="root"`) || strings.Contains(raw, `id="app"`) || strings.Contains(strings.ToLower(raw), "enable javascript"))

	withoutNoise := reNoiseBlock.ReplaceAllString(raw, "\n")
	withBreaks := reBlockTag.ReplaceAllString(withoutNoise, "\n")
	plain := html.UnescapeString(reAnyTag.ReplaceAllString(withBreaks, " "))

	lines := strings.Split(plain, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		collapsed := strings.TrimSpace(reSpaces.ReplaceAllString(line, " "))
		if collapsed != "" {
			kept = append(kept, collapsed)
		}
	}
	cleaned := strings.TrimSpace(reMultiBlank.ReplaceAllString(strings.Join(kept, "\n"), "\n\n"))
	spaShell := hasScriptOrRoot && len([]rune(cleaned)) < spaThinThreshold
	return title, cleaned, spaShell
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s, false
	}
	return string(runes[:maxRunes]), true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
