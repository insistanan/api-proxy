package sensitive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// 保留长 token 片段（12 位起，含大小写/非 base32 数字的改写）或带完整
// 终止标记的 token；随后严格验证 13 位 base32、类型、后缀、边界与授权。
// 更短且没有终止标记的片段与 MASKED_SECRET_REDACTED 等源码标识符无法
// 无歧义区分，按普通文本处理；不要把这个完整字段判定用于流式尾部暂存。
func isPlaceholderCandidate(token string) bool {
	// token 已按 ASCII 标识符边界截取；下划线前至少保留一个类型字符。
	// 逐段扫描避免每个合法占位符同时执行候选正则和完整格式正则。
	for index := len("MASKED_") + 1; index < len(token); index++ {
		if token[index] != '_' {
			continue
		}
		end := index + 1
		for end < len(token) && token[end] != '_' {
			end++
		}
		if end-index-1 >= 12 || end > index+1 && (strings.HasPrefix(token[end:], "_END") || strings.HasPrefix(token[end:], "_PRESERVE_EXACTLY")) {
			return true
		}
		index = end - 1
	}
	return false
}

func nextPlaceholderCandidate(text string, offset int) (int, int) {
	for offset < len(text) {
		index := strings.Index(text[offset:], "MASKED_")
		if index < 0 {
			break
		}
		start := offset + index
		end := start + len("MASKED_")
		for end < len(text) && isPlaceholderIdentifierByte(text[end]) {
			end++
		}
		if isPlaceholderCandidate(text[start:end]) {
			return start, end
		}
		offset = end
	}
	return -1, -1
}

// ContainsPlaceholderCandidate 用于不能改写的签名字段与 JSON 键，同校验入口共享边界。
func ContainsPlaceholderCandidate(text string) bool {
	start, _ := nextPlaceholderCandidate(text, 0)
	return start >= 0
}

// IsProtocolStructuralField 仅用于协议外壳，工具业务对象中的同名键不适用。
func IsProtocolStructuralField(key string) bool {
	switch key {
	case "type", "object", "id", "item_id", "call_id", "model", "role", "name", "status", "finish_reason", "stop_reason",
		"signature", "thoughtSignature", "thoughtsignature", "thought_signature", "encrypted_content", "data", "image_url", "url":
		return true
	case "delta", "text", "content", "choices", "candidates", "parts", "index", "output_index", "content_index",
		"summary_index", "sequence_number", "arguments", "input", "args", "partial_json", "tool_calls", "function",
		"functionCall", "function_call", "item", "response", "message", "usage", "logprobs", "finishReason":
		return false
	}
	switch strings.ToLower(key) {
	case "type", "object", "id", "item_id", "call_id", "model", "role", "name", "status", "finish_reason", "stop_reason",
		"signature", "thoughtsignature", "thought_signature", "encrypted_content", "data", "image_url", "url":
		return true
	default:
		return false
	}
}

// IsSignedProtocolValue 保护需要原样回传的思考块及签名绑定内容。
func IsSignedProtocolValue(value map[string]interface{}) bool {
	typeName, _ := value["type"].(string)
	return typeName == "thinking" || typeName == "thinking_delta" || typeName == "redacted_thinking" ||
		typeName == "compaction" || typeName == "compaction_summary" || typeName == "compaction_delta" ||
		value["thought"] == true || value["thoughtSignature"] != nil || value["thought_signature"] != nil
}

// ValidateToolText 在工具交付前拒绝未知或破损占位符，不输出敏感原文。
func (v *Vault) ValidateToolText(text string) error {
	return v.validatePlaceholders(text, false)
}

func (v *Vault) validatePlaceholders(text string, request bool) error {
	for offset := 0; offset < len(text); {
		start, end := nextPlaceholderCandidate(text, offset)
		if start < 0 {
			break
		}
		token := text[start:end]
		if len(token) > maxPlaceholderBytes || reservedPlaceholderPattern.FindString(token) != token || start > 0 && isPlaceholderIdentifierByte(text[start-1]) {
			if request {
				return fmt.Errorf("请求包含破损或与其他标识符粘连的脱敏占位符，无法保证可逆还原")
			}
			return fmt.Errorf("工具参数包含不完整或已被改写的脱敏占位符")
		}
		if request {
			v.mu.RLock()
			_, known := v.byPlaceholder[token]
			v.mu.RUnlock()
			if !known {
				return fmt.Errorf("请求包含未获会话授权的脱敏占位符，请使用稳定会话标识并提供完整原始历史")
			}
			offset = end
			continue
		}
		if _, ok := v.lookupPlaceholder(token); !ok {
			if err := v.Err(); err != nil {
				return err
			}
			return fmt.Errorf("工具参数的脱敏占位符未获当前请求或会话授权，拒绝交付")
		}
		offset = end
	}
	return v.Err()
}

// ValidateRequestPlaceholders 防止伪造占位符绕过检测；必须由当前映射解释其来源。
func (v *Vault) ValidateRequestPlaceholders(text string) error {
	return v.validatePlaceholders(text, true)
}

func decodeToolJSON(body []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("待还原工具参数不是有效 JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("待还原工具参数包含多余 JSON 内容")
	}
	return value, nil
}

func (v *Vault) ValidateToolJSON(body []byte) error {
	value, err := decodeToolJSON(body)
	if err != nil {
		return err
	}
	if !bytes.Contains(body, maskedPrefixBytes) && !bytes.ContainsRune(body, '\\') {
		return nil
	}
	return v.validateToolValue(value)
}

func (v *Vault) validateToolValue(value any) error {
	switch typed := value.(type) {
	case string:
		if !strings.Contains(typed, "MASKED_") && !strings.ContainsRune(typed, '\\') {
			return nil
		}
		trimmed := strings.TrimSpace(typed)
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
			return v.ValidateToolJSON([]byte(trimmed))
		}
		return v.ValidateToolText(typed)
	case map[string]interface{}:
		for key, child := range typed {
			if ContainsPlaceholderCandidate(key) {
				return fmt.Errorf("工具参数键包含脱敏占位符，无法保持 schema")
			}
			if err := v.validateToolValue(child); err != nil {
				return err
			}
		}
	case []interface{}:
		for _, child := range typed {
			if err := v.validateToolValue(child); err != nil {
				return err
			}
		}
	}
	return nil
}
