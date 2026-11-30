package visionlayer

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"insistanan/api-proxy/internal/protocol/types"
)

func extractUserText(value interface{}) string {
	var parts []string
	collectText(value, &parts)
	if len(parts) == 0 {
		return ""
	}
	// 先定位需要的末尾片段，避免为了最多 2000 字节的分析问题拼接整份历史。
	parts[0] = strings.TrimLeftFunc(parts[0], unicode.IsSpace)
	parts[len(parts)-1] = strings.TrimRightFunc(parts[len(parts)-1], unicode.IsSpace)
	remaining := 2000
	clipped := false
	for start := len(parts) - 1; start >= 0; start-- {
		if len(parts[start]) > remaining {
			offset := len(parts[start]) - remaining
			// 保留原有字节预算，从完整字符的起点截取，避免切断中文或 emoji。
			for offset < len(parts[start]) && !utf8.RuneStart(parts[start][offset]) {
				offset++
			}
			parts[start] = parts[start][offset:]
			parts = parts[start:]
			clipped = true
			break
		}
		remaining -= len(parts[start])
		if remaining == 0 {
			parts = parts[start:]
			break
		}
		remaining-- // 多个片段之间保留原有换行，包括截断点恰好落在换行上的情况。
	}
	if len(parts) == 1 && clipped {
		// 单片段的 Join 不分配，需复制短结果，避免截断后的问题持有整段长正文。
		return strings.Clone(parts[0])
	}
	return strings.Join(parts, "\n")
}

func resolveVisionAnalysisProfile(userText string) visionAnalysisProfile {
	userIntent := strings.TrimSpace(userText)
	if userIntent == "" {
		userIntent = "用户未提供文字问题，请根据图片内容进行可靠观察。"
	}
	return visionAnalysisProfile{userIntent: userIntent}
}

func collectText(value interface{}, parts *[]string) {
	switch current := value.(type) {
	case map[string]interface{}:
		if typeValue, _ := current["type"].(string); strings.EqualFold(typeValue, "text") || strings.EqualFold(typeValue, "input_text") {
			if text, ok := current["text"].(string); ok && strings.TrimSpace(text) != "" {
				*parts = append(*parts, text)
			}
			return
		}
		// Gemini 格式: 无 type 字段, 直接 {"text": "..."}
		if _, hasType := current["type"]; !hasType {
			if text, ok := current["text"].(string); ok && strings.TrimSpace(text) != "" {
				*parts = append(*parts, text)
				return
			}
		}
		if role, ok := current["role"].(string); ok {
			if !strings.EqualFold(strings.TrimSpace(role), "user") {
				return
			}
			for _, key := range []string{"content", "parts"} {
				if child, exists := current[key]; exists {
					collectText(child, parts)
				}
			}
			return
		}
		for _, key := range []string{"messages", "contents", "input", "content", "parts"} {
			if child, exists := current[key]; exists {
				collectText(child, parts)
			}
		}
	case []interface{}:
		for _, child := range current {
			collectText(child, parts)
		}
	case string:
		if strings.TrimSpace(current) != "" {
			*parts = append(*parts, current)
		}
	}
}

func extractResponseText(response *types.ClaudeResponse) string {
	if response == nil {
		return ""
	}
	parts := make([]string, 0, len(response.Content))
	for _, block := range response.Content {
		if strings.EqualFold(block.Type, "text") && strings.TrimSpace(block.Text) != "" {
			parts = append(parts, strings.TrimSpace(block.Text))
		}
	}
	return strings.Join(parts, "\n")
}
