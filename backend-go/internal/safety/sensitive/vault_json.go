package sensitive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// RestoreJSON 还原协议正文，保留协议身份、签名和不透明载荷。
func (v *Vault) RestoreJSON(body []byte) ([]byte, error) {
	return v.restoreJSONBody(body, false)
}

// RestoreToolJSON 还原工具业务值，name/id/type 等业务键的值也必须恢复。
func (v *Vault) RestoreToolJSON(body []byte) ([]byte, error) {
	if err := v.ValidateToolJSON(body); err != nil {
		return nil, err
	}
	return v.restoreJSONBody(body, true)
}

func (v *Vault) restoreJSONBody(body []byte, business bool) ([]byte, error) {
	if v == nil || len(body) == 0 {
		return body, nil
	}
	if err := v.Err(); err != nil {
		return nil, err
	}
	if !bytes.Contains(body, []byte("MASKED_")) && !bytes.ContainsRune(body, '\\') {
		return body, nil
	}
	var value interface{}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		restored := v.Restore(string(body))
		return []byte(restored), v.Err()
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != nil {
		if err != io.EOF {
			return nil, fmt.Errorf("解析待还原响应体尾部失败: %w", err)
		}
	} else {
		return nil, fmt.Errorf("解析待还原响应体失败: JSON 包含多个顶层值")
	}
	value = restoreJSONValue(value, v, business)
	if err := v.Err(); err != nil {
		return nil, err
	}
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("序列化已还原响应体失败: %w", err)
	}
	return bytes.TrimSuffix(output.Bytes(), []byte("\n")), nil
}

func restoreJSONValue(value interface{}, vault *Vault, business bool) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		if !business && IsSignedProtocolValue(typed) {
			// 签名工具调用不能同时提供改写参数与有效签名，明确拒绝这种交付。
			if call, ok := typed["functionCall"].(map[string]interface{}); ok {
				encoded, err := json.Marshal(call["args"])
				if err != nil || ContainsPlaceholderCandidate(string(encoded)) {
					vault.setError(fmt.Errorf("签名工具参数包含脱敏占位符，无法安全还原并保持签名"))
				}
			}
			return value
		}
		for key, item := range typed {
			if !business && IsProtocolStructuralField(key) {
				continue
			}
			toolValue := !business && (key == "args" && typed["name"] != nil ||
				key == "input" && (typed["type"] == "tool_use" || typed["type"] == "custom_tool_call" || typed["type"] == "tool_search_call") ||
				key == "arguments" && (typed["type"] == "function_call" || typed["type"] == "tool_search_call" || typed["name"] != nil))
			// Chat/Responses 的工具参数是 JSON 内嵌字符串；先还原其 JSON 值，
			// 避免明文中的引号、反斜杠或换行破坏客户端将要解析的参数。
			if toolValue && key == "arguments" {
				if encoded, ok := item.(string); ok {
					restored, err := vault.RestoreToolJSON([]byte(encoded))
					if err != nil {
						vault.setError(err)
						return value
					}
					typed[key] = string(restored)
					continue
				}
			}
			if toolValue {
				if err := vault.validateToolValue(item); err != nil {
					vault.setError(err)
					return value
				}
			}
			typed[key] = restoreJSONValue(item, vault, business || toolValue)
		}
	case []interface{}:
		for index, item := range typed {
			typed[index] = restoreJSONValue(item, vault, business)
		}
	case string:
		if business && (strings.Contains(typed, "MASKED_") || strings.Contains(typed, "\\")) {
			trimmed := strings.TrimSpace(typed)
			if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
				restored, err := vault.RestoreToolJSON([]byte(typed))
				if err != nil {
					vault.setError(err)
					return value
				}
				return string(restored)
			}
		}
		return vault.Restore(typed)
	}
	return value
}
