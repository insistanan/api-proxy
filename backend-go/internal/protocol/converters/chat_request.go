package converters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

// ChatRequest 区分入口路由字段与可复用的原生载荷。兼容解析结果不用于重写请求。
type ChatRequest struct {
	Model    string
	Stream   bool
	Messages []any
	Payload  map[string]any
}

// DecodeChatPayload 为候选保留扩展字段、原始大小写和数字字面量。
func DecodeChatPayload(body []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	if len(bytes.Trim(body[decoder.InputOffset():], " \t\r\n")) != 0 {
		return nil, fmt.Errorf("请求体只能包含一个 JSON 对象")
	}
	return payload, nil
}

// DecodeChatRequest 只检查入口字段类型。工具支持范围和推理等级由实际渠道判断。
func DecodeChatRequest(body []byte) (*ChatRequest, error) {
	payload, err := DecodeChatPayload(body)
	if err != nil {
		return nil, err
	}
	// map 无法还原被覆盖的类型错误，也不保留大小写别名之间的赋值顺序。
	// 此时沿用结构体解析，并让观测和出站各自按原来的数字口径读取原文。
	if count, ok := chatMapStrings(payload); !ok || count != chatWireStrings(body) {
		var typed types.OpenAIRequest
		if err := json.Unmarshal(body, &typed); err != nil {
			return nil, err
		}
		request := &ChatRequest{Model: typed.Model, Stream: typed.Stream}
		for _, message := range typed.Messages {
			if strings.EqualFold(message.Role, "user") {
				request.Messages = append(request.Messages, map[string]any{"role": message.Role, "content": message.Content})
			}
		}
		return request, nil
	}
	if err := chatStringFields(payload, "model", "reasoning_effort", "prompt_cache_key"); err != nil {
		return nil, err
	}
	for _, field := range []string{"stream", "parallel_tool_calls"} {
		if _, ok := payload[field].(bool); !ok && payload[field] != nil {
			return nil, fmt.Errorf("%s 必须是布尔值", field)
		}
	}
	for _, field := range []string{"max_completion_tokens", "max_tokens", "temperature", "top_p"} {
		if payload[field] == nil {
			continue
		}
		n, ok := payload[field].(json.Number)
		if !ok {
			return nil, fmt.Errorf("%s 必须是数字", field)
		}
		if field == "max_tokens" || field == "max_completion_tokens" {
			if _, err := strconv.Atoi(n.String()); err != nil {
				return nil, fmt.Errorf("%s 必须是整数", field)
			}
		}
	}
	if raw := payload["stop"]; raw != nil {
		values, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("stop 必须是字符串数组")
		}
		for _, value := range values {
			if _, ok := value.(string); !ok && value != nil {
				return nil, fmt.Errorf("stop 必须是字符串数组")
			}
		}
	}
	if err := checkChatObjects(payload["messages"], "messages", func(message map[string]any) error {
		if err := chatStringFields(message, "role", "reasoning_content", "tool_call_id"); err != nil {
			return err
		}
		return checkChatObjects(message["tool_calls"], "tool_calls", func(call map[string]any) error {
			return checkChatFunction(call, "arguments")
		})
	}); err != nil {
		return nil, err
	}
	if err := checkChatObjects(payload["tools"], "tools", func(tool map[string]any) error {
		return checkChatFunction(tool, "description")
	}); err != nil {
		return nil, err
	}
	model, _ := payload["model"].(string)
	stream, _ := payload["stream"].(bool)
	messages, _ := payload["messages"].([]any)
	return &ChatRequest{Model: model, Stream: stream, Messages: messages, Payload: payload}, nil
}

// 输入已通过 JSON 解码。重复键会使 map 至少丢一个键字符串；比较字符串总数
// 就能发现任意层级的覆盖，无须给每个对象另建一份键集合。
func chatWireStrings(body []byte) int {
	quotes := 0
	for {
		i := bytes.IndexByte(body, '"')
		if i < 0 {
			return quotes / 2
		}
		j := i
		for j > 0 && body[j-1] == '\\' {
			j--
		}
		if (i-j)%2 == 0 {
			quotes++
		}
		body = body[i+1:]
	}
}

func chatMapStrings(value any) (int, bool) {
	count := 0
	switch v := value.(type) {
	case map[string]any:
		count = len(v)
		for key, item := range v {
			if chatFieldAlias(key) {
				return 0, false
			}
			n, ok := chatMapStrings(item)
			if !ok {
				return 0, false
			}
			count += n
		}
	case []any:
		for _, item := range v {
			n, ok := chatMapStrings(item)
			if !ok {
				return 0, false
			}
			count += n
		}
	case string:
		return 1, true
	case json.Number:
		// UseNumber 可接受超出 float64 范围的数，但旧入口和会话观测会拒绝。
		_, err := v.Float64()
		return 0, err == nil
	}
	return count, true
}

func chatFieldAlias(key string) bool {
	// 规范字段全是小写 ASCII；只有可能涉及大小写折叠时才逐个匹配。
	if strings.IndexFunc(key, func(r rune) bool { return r >= 128 || r >= 'A' && r <= 'Z' }) < 0 {
		return false
	}
	for _, field := range [...]string{
		"model", "messages", "max_completion_tokens", "max_tokens", "temperature", "top_p", "stop",
		"stream", "stream_options", "tools", "tool_choice", "parallel_tool_calls", "response_format",
		"reasoning_effort", "prompt_cache_key", "role", "content", "reasoning_content", "tool_calls",
		"tool_call_id", "id", "type", "function", "name", "arguments", "description", "parameters",
	} {
		if strings.EqualFold(key, field) {
			return true
		}
	}
	return false
}

func chatStringFields(obj map[string]any, fields ...string) error {
	for _, field := range fields {
		if _, ok := obj[field].(string); !ok && obj[field] != nil {
			return fmt.Errorf("%s 必须是字符串", field)
		}
	}
	return nil
}

func checkChatObjects(raw any, field string, check func(map[string]any) error) error {
	if raw == nil {
		return nil
	}
	items, ok := raw.([]any)
	if !ok {
		return fmt.Errorf("%s 必须是数组", field)
	}
	for i, item := range items {
		object, ok := item.(map[string]any)
		if !ok && item != nil {
			return fmt.Errorf("%s[%d] 必须是对象", field, i)
		}
		if err := check(object); err != nil {
			return fmt.Errorf("%s[%d]: %w", field, i, err)
		}
	}
	return nil
}

func checkChatFunction(tool map[string]any, field string) error {
	if err := chatStringFields(tool, "type"); err != nil {
		return err
	}
	if field == "arguments" {
		if err := chatStringFields(tool, "id"); err != nil {
			return err
		}
	}
	function, ok := tool["function"].(map[string]any)
	if !ok && tool["function"] != nil {
		return fmt.Errorf("function 必须是对象")
	}
	return chatStringFields(function, "name", field)
}
