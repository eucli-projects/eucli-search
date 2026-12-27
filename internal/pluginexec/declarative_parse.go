package pluginexec

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"eucli-search/internal/protocol"
)

func parseDeclarativeResponse(opName string, spec protocol.ResponseSpec, req protocol.ExecuteRequest, body []byte, contentType string) (protocol.ExecuteResult, error) {
	if spec.PlainTextBody {
		text := strings.TrimSpace(string(body))
		if opName == protocol.CapExtract {
			return protocol.ExecuteResult{
				Document: &protocol.ExtractDocument{
					URL:         req.URL,
					Content:     text,
					ContentType: contentType,
				},
			}, nil
		}
		return protocol.ExecuteResult{
			Items: []protocol.SearchItem{{Title: req.Query, URL: req.URL, Snippet: text, Content: text}},
		}, nil
	}

	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return protocol.ExecuteResult{}, &protocol.ProviderError{
			Category: protocol.ErrCatUpstream,
			Message:  fmt.Sprintf("解析上游 JSON 响应失败: %v", err),
		}
	}
	if err := verifyBusinessCode(doc, spec); err != nil {
		return protocol.ExecuteResult{}, err
	}

	res := protocol.ExecuteResult{
		Answer:  extractFirstString(doc, spec.AnswerPath),
		CostUSD: extractFirstFloat(doc, spec.CostPath),
		Credits: extractFirstFloat(doc, spec.CreditsPath),
	}
	if opName == protocol.CapExtract {
		content := extractFirstString(doc, spec.ExtractContentPath)
		if content == "" {
			return protocol.ExecuteResult{}, &protocol.ProviderError{
				Category: protocol.ErrCatUpstream,
				Message:  "上游响应未包含有效正文内容",
			}
		}
		res.Document = &protocol.ExtractDocument{
			URL:         req.URL,
			Title:       extractFirstString(doc, spec.ExtractTitlePath),
			Content:     content,
			ContentType: contentType,
		}
		return res, nil
	}

	rawItems := extractFirstSlice(doc, spec.ItemsPath)
	items := make([]protocol.SearchItem, 0, len(rawItems))
	for _, rawItem := range rawItems {
		item := mapSearchItem(rawItem, spec.Fields)
		if item.URL == "" && item.Title == "" && item.Snippet == "" {
			continue
		}
		items = append(items, item)
	}
	res.Items = items
	return res, nil
}

func verifyBusinessCode(doc any, spec protocol.ResponseSpec) error {
	if spec.CodeField == "" || spec.ExpectedCode == nil {
		return nil
	}
	val, ok := lookupDotPath(doc, spec.CodeField)
	if !ok {
		return nil
	}
	codeFloat, ok := toFloat(val)
	if !ok {
		return nil
	}
	codeInt := int(codeFloat)
	if codeInt == *spec.ExpectedCode {
		return nil
	}
	msg := ""
	if spec.MessageField != "" {
		msg = extractFirstString(doc, []string{spec.MessageField})
	}
	cat := protocol.ErrCatUpstream
	if containsInt(spec.AuthStatusCodes, codeInt) {
		cat = protocol.ErrCatAuth
	} else if containsInt(spec.QuotaStatusCodes, codeInt) {
		cat = protocol.ErrCatQuota
	} else if containsInt(spec.RateLimitStatusCodes, codeInt) {
		cat = protocol.ErrCatRateLimit
	}
	return &protocol.ProviderError{
		Category: cat,
		Code:     strconv.Itoa(codeInt),
		Message:  fmt.Sprintf("上游业务错误码 %d: %s", codeInt, msg),
	}
}

func mapSearchItem(raw any, fields protocol.FieldMapping) protocol.SearchItem {
	title := extractFirstString(raw, fields.Title)
	itemURL := extractFirstString(raw, fields.URL)
	snippet := extractFirstString(raw, fields.Snippet)
	content := extractFirstString(raw, fields.Content)
	if snippet == "" && content != "" {
		snippet = content
	}
	return protocol.SearchItem{
		Title:       title,
		URL:         itemURL,
		Snippet:     snippet,
		Content:     content,
		PublishedAt: extractFirstString(raw, fields.PublishedAt),
		Author:      extractFirstString(raw, fields.Author),
		Score:       extractFirstFloat(raw, fields.Score),
	}
}

func extractFirstString(doc any, paths []string) string {
	for _, p := range paths {
		val, ok := lookupDotPath(doc, p)
		if !ok {
			continue
		}
		if s := valueToText(val); s != "" {
			return s
		}
	}
	return ""
}

func extractFirstFloat(doc any, paths []string) *float64 {
	for _, p := range paths {
		val, ok := lookupDotPath(doc, p)
		if !ok {
			continue
		}
		if f, ok := toFloat(val); ok {
			cp := f
			return &cp
		}
	}
	return nil
}

func extractFirstSlice(doc any, paths []string) []any {
	for _, p := range paths {
		val, ok := lookupDotPath(doc, p)
		if !ok {
			continue
		}
		if arr, ok := val.([]any); ok {
			return arr
		}
	}
	return nil
}

func lookupDotPath(doc any, dotPath string) (any, bool) {
	if dotPath == "" {
		return nil, false
	}
	cur := doc
	for _, seg := range strings.Split(dotPath, ".") {
		switch typed := cur.(type) {
		case map[string]any:
			next, ok := typed[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(typed) {
				return nil, false
			}
			cur = typed[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func valueToText(val any) string {
	switch t := val.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case []any:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			if s := valueToText(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
}

func toFloat(val any) (float64, bool) {
	switch t := val.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	default:
		return 0, false
	}
}
