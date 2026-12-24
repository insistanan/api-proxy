package proxycore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

func ExtractPromptsFromClaude(messages []types.ClaudeMessage) []string {
	prompts := make([]string, 0, 3)
	for _, msg := range messages {
		if strings.EqualFold(msg.Role, "user") {
			appendPromptsFromContent(&prompts, msg.Content, 3)
		}
	}
	return prompts
}

// ExtractPromptsFromOpenAI 只读取原生 Chat 中的用户消息，不为提示词再解码一份历史。
func ExtractPromptsFromOpenAI(messages []any) []string {
	prompts := make([]string, 0, 3)
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		role, _ := msg["role"].(string)
		if strings.EqualFold(role, "user") {
			appendPromptsFromContent(&prompts, msg["content"], 3)
			if len(prompts) == 3 {
				break
			}
		}
	}
	return prompts
}

// AppendResponsesItemPrompts 按入口解码顺序收集用户提示词。工具输出也会解码到 Content，需先检查类型。
func AppendResponsesItemPrompts(prompts []string, item types.ResponsesItem) []string {
	if len(prompts) >= 3 || item.Role != "" && !strings.EqualFold(item.Role, "user") {
		return prompts
	}
	switch item.Type {
	case "message", "text", "input_text":
		appendPromptsFromContent(&prompts, item.Content, 3)
	}
	return prompts
}

func ExtractPromptsFromGemini(contents []types.GeminiContent) []string {
	prompts := make([]string, 0, 3)
	for _, content := range contents {
		if content.Role != "" && !strings.EqualFold(content.Role, "user") {
			continue
		}
		for _, part := range content.Parts {
			appendPrompt(&prompts, part.Text, 3)
		}
	}
	return prompts
}

// extractLatestUserPrompt 用于单次调用摘要，跳过工具结果并从最近的用户文本开始查找。
// 会话标题仍使用原来的首条提示词；这里接收安全管线处理后的 JSON 正文。
func extractLatestUserPrompt(apiKind string, body []byte) (string, error) {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(body) {
		var root map[string]interface{}
		if err := json.Unmarshal(body, &root); err != nil {
			return "", fmt.Errorf("解析调用摘要的请求正文失败: %w", err)
		}
		return "", nil
	}
	var itemsVal gjson.Result
	switch apiKind {
	case "messages", "chat":
		itemsVal = gjson.GetBytes(body, "messages")
	case "responses":
		itemsVal = gjson.GetBytes(body, "input")
		if itemsVal.Type == gjson.String {
			if strings.TrimSpace(itemsVal.Str) != "" {
				if p := normalizePrompt(itemsVal.Str); p != "" {
					return p, nil
				}
			}
			return "", nil
		}
	case "gemini":
		itemsVal = gjson.GetBytes(body, "contents")
	default:
		return "", nil
	}
	if !itemsVal.IsArray() {
		return "", nil
	}
	items := itemsVal.Array()
	contentField := "content"
	if apiKind == "gemini" {
		contentField = "parts"
	}
	for index := len(items) - 1; index >= 0; index-- {
		item := items[index]
		if !item.IsObject() {
			continue
		}
		var role, itemType string
		if r := item.Get("role"); r.Type == gjson.String {
			role = r.Str
		}
		if t := item.Get("type"); t.Type == gjson.String {
			itemType = t.Str
		}
		implicitUser := role == "" && (apiKind == "gemini" || (apiKind == "responses" && (itemType == "" || itemType == "message")))
		if !strings.EqualFold(role, "user") && !implicitUser {
			continue
		}
		content := item.Get(contentField)
		if content.Type == gjson.String {
			if p := normalizePrompt(content.Str); p != "" {
				return p, nil
			}
			continue
		}
		if content.IsArray() {
			var found string
			content.ForEach(func(_, part gjson.Result) bool {
				if !part.IsObject() {
					return true
				}
				if apiKind == "gemini" {
					if th := part.Get("thought"); th.Type == gjson.True {
						return true
					}
				} else {
					bt := part.Get("type")
					if bt.Type != gjson.String || (bt.Str != "text" && bt.Str != "input_text") {
						return true
					}
				}
				if txt := part.Get("text"); txt.Type == gjson.String {
					if p := normalizePrompt(txt.Str); p != "" {
						found = p
						return false
					}
				}
				return true
			})
			if found != "" {
				return found, nil
			}
		}
	}
	return "", nil
}

// NormalizePromptTexts 把已提取的纯文本提示词按会话观测口径清洗、去重，至多保留 3 条。
func NormalizePromptTexts(texts ...string) []string {
	prompts := make([]string, 0, len(texts))
	for _, text := range texts {
		appendPrompt(&prompts, text, 3)
	}
	return prompts
}

func ExtractPromptJSONFieldPrompts(bodyBytes []byte, field string) []string {
	var payload map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil
	}
	prompts := make([]string, 0, 3)
	appendPromptsFromContent(&prompts, payload[field], 3)
	return prompts
}

func appendPromptsFromContent(prompts *[]string, content interface{}, limit int) {
	if len(*prompts) >= limit {
		return
	}
	switch value := content.(type) {
	case string:
		appendPrompt(prompts, value, limit)
	case []types.ClaudeContent:
		for _, block := range visionmedia.NormalizeContentBlocks(value) {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
				appendPrompt(prompts, text, limit)
			}
		}
	case []types.ContentBlock:
		for _, block := range visionmedia.NormalizeContentBlocks(value) {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
				appendPrompt(prompts, text, limit)
			}
		}
	case []interface{}:
		for _, item := range value {
			appendPromptsFromContent(prompts, item, limit)
			if len(*prompts) >= limit {
				return
			}
		}
	case map[string]interface{}:
		if text, ok := visionmedia.ExtractTextFromBlock(value); ok {
			appendPrompt(prompts, text, limit)
		}
		for _, key := range []string{"content", "text", "input_text"} {
			appendPromptsFromContent(prompts, value[key], limit)
			if len(*prompts) >= limit {
				return
			}
		}
	}
}

func appendPrompt(prompts *[]string, prompt string, limit int) {
	prompt = normalizePrompt(prompt)
	if prompt == "" || len(*prompts) >= limit {
		return
	}
	for _, current := range *prompts {
		if current == prompt {
			return
		}
	}
	*prompts = append(*prompts, prompt)
}

func normalizePrompt(prompt string) string {
	prompt = cleanAndExtractRealPrompt(prompt)
	return strings.TrimSpace(strings.ReplaceAll(prompt, "\r\n", "\n"))
}

func cleanAndExtractRealPrompt(prompt string) string {
	return conversation.NormalizeUserPrompt(prompt)
}
