package upstreamreq

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
)

// 只允许由本文件验证过的 JSON 使用此类型，编码时直接复制而不重复扫描。
type antigravityRawJSON string

// 只展开需要清洗的系统字段，历史消息、工具定义和图片保留为原始 JSON，
// 避免每轮仅改身份时仍为整段历史构建临时对象树。
func decodeAntigravityPayload(body []byte, format string) (map[string]interface{}, error) {
	var field string
	switch format {
	case BodyFormatMessages:
		field = "system"
	case BodyFormatResponses:
		field = "instructions"
	case BodyFormatGemini:
		field = "systemInstruction"
	case BodyFormatChat:
		field = "messages"
	default:
		return nil, fmt.Errorf("不支持的身份请求体格式 %q", format)
	}
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("身份请求体不是合法 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil, fmt.Errorf("身份请求体必须为 JSON 对象")
	}
	payload := make(map[string]interface{})
	var fieldErr error
	var cache gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		switch {
		case name == field || format == BodyFormatGemini && (name == "systemInstruction" || name == "system_instruction"):
			if _, exists := payload[field]; exists {
				fieldErr = fmt.Errorf("请求体字段 %s 重复", field)
				return false
			}
			field = name
		case format == BodyFormatGemini && (name == "cachedContent" || name == "cached_content"):
			if cache.Exists() {
				fieldErr = fmt.Errorf("Gemini 缓存引用重复")
				return false
			}
			if value.Type != gjson.String && value.Type != gjson.Null {
				fieldErr = fmt.Errorf("%s 必须是字符串", name)
				return false
			}
			cache = value
		}
		payload[name] = antigravityRawJSON(value.Raw)
		return true
	})
	if fieldErr != nil {
		return nil, fieldErr
	}
	// 引用显式缓存时，前缀由缓存资源持有，不能再附加 systemInstruction。
	if cache.Str != "" {
		return nil, nil
	}
	if value, exists := payload[field]; exists {
		var decoded interface{}
		var err error
		if format == BodyFormatChat {
			decoded, err = decodeAntigravityChatMessages(string(value.(antigravityRawJSON)))
		} else {
			decoded, err = decodeIdentityJSON([]byte(value.(antigravityRawJSON)))
		}
		if err != nil {
			return nil, err
		}
		payload[field] = decoded
	}
	return payload, nil
}

// 原始字段已由解码入口验证，只复制原始字段；交给 json.Encoder 会再次扫描
// 整段历史进行压缩与转义，即使没有改动历史也会增加随历史长度增长的开销。
func encodeAntigravityPayload(payload map[string]interface{}, bodySize int) ([]byte, error) {
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]byte, 0, bodySize+len(antigravityIdentityPrompt)+256)
	out = append(out, '{')
	for index, key := range keys {
		if index > 0 {
			out = append(out, ',')
		}
		encodedKey, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		out = append(out, encodedKey...)
		out = append(out, ':')
		out, err = appendAntigravityJSON(out, payload[key])
		if err != nil {
			return nil, err
		}
	}
	return append(out, '}'), nil
}

func appendAntigravityJSON(out []byte, value interface{}) ([]byte, error) {
	switch value := value.(type) {
	case antigravityRawJSON:
		return append(out, value...), nil
	case []interface{}:
		out = append(out, '[')
		for index, item := range value {
			if index > 0 {
				out = append(out, ',')
			}
			var err error
			out, err = appendAntigravityJSON(out, item)
			if err != nil {
				return nil, err
			}
		}
		return append(out, ']'), nil
	default:
		encoded, err := codec.MarshalJSONNoEscape(value)
		if err != nil {
			return nil, err
		}
		return append(out, encoded...), nil
	}
}

func decodeIdentityJSON(raw []byte) (interface{}, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func decodeAntigravityChatMessages(raw string) (interface{}, error) {
	root := gjson.Parse(raw)
	if !root.IsArray() {
		return decodeIdentityJSON([]byte(raw))
	}
	messages := root.Array()
	decoded := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		var role gjson.Result
		if message.IsObject() {
			// 与 encoding/json 一致，重复字段使用最后一个值。
			message.ForEach(func(key, value gjson.Result) bool {
				if key.String() == "role" {
					role = value
				}
				return true
			})
		}
		if role.Type != gjson.String || (role.Str != "system" && role.Str != "developer") {
			decoded = append(decoded, antigravityRawJSON(message.Raw))
			continue
		}
		value, err := decodeIdentityJSON([]byte(message.Raw))
		if err != nil {
			return nil, err
		}
		decoded = append(decoded, value)
	}
	return decoded, nil
}
