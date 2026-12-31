package streammode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	respitems "insistanan/api-proxy/internal/protocol/items"
)

// ResponseSSEToJSON 汇总同协议事件，必须有协议终态，截断和错误流不能伪装成成功。
// maximum 限制实际消费的 SSE 字节，防止非流式客户端造成无界缓冲。
func ResponseSSEToJSON(ctx context.Context, protocol string, body io.Reader, maximum int64) ([]byte, error) {
	if maximum <= 0 {
		return nil, fmt.Errorf("流式汇总大小上限必须大于零")
	}
	limited := &io.LimitedReader{R: body, N: maximum + 1}
	scanner := codec.NewSSEEventReaderWithLimit(ctx, limited, maximum)
	defer scanner.Release()
	collector := nativeStreamCollector{protocol: protocol, blocks: make(map[int]map[string]any), arguments: make(map[int]*strings.Builder), closed: make(map[int]bool), choices: make(map[int]map[string]any)}
	if protocol == "responses" {
		collector.responses = respitems.NewResponsesOutputCollector()
	}
	for scanner.Scan() {
		if limited.N <= 0 {
			return nil, fmt.Errorf("%w：上游流式汇总超过 %d 字节上限", codec.ErrResponseLimit, maximum)
		}
		event := scanner.Event()
		if event.Data == "" {
			continue
		}
		if event.Data == "[DONE]" {
			break
		}
		payload, err := streamObject([]byte(event.Data))
		if err != nil {
			return nil, scanner.DataError(fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err))
		}
		if event.Name == "error" || payload["type"] == "error" || payload["error"] != nil || payload["type"] == "response.failed" {
			return nil, &codec.StreamEventError{Payload: event.Data}
		}
		stop, err := collector.feed(payload)
		if err != nil {
			return nil, contract.ResponseValidationError(codec.ErrInvalidEvent, err)
		}
		if stop {
			break
		}
	}
	if limited.N <= 0 {
		return nil, fmt.Errorf("%w：上游流式汇总超过 %d 字节上限", codec.ErrResponseLimit, maximum)
	}
	if err := codec.CheckStreamCompletion(ctx, collector.completed(), scanner.Err()); err != nil {
		return nil, err
	}
	payload, err := collector.result()
	if err != nil {
		return nil, err
	}
	materializeStreamText(payload)
	encoded, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return nil, err
	}
	if err := validateNativeStreamPayload(protocol, payload, encoded); err != nil {
		return nil, contract.ResponseValidationError(codec.ErrInvalidEvent, err)
	}
	return encoded, nil
}

type nativeStreamCollector struct {
	protocol  string
	root      map[string]any
	blocks    map[int]map[string]any
	arguments map[int]*strings.Builder
	closed    map[int]bool
	choices   map[int]map[string]any
	responses *respitems.ResponsesOutputCollector
	terminal  bool
}

func streamIndex(value any) (int, error) {
	if value == nil {
		return 0, nil // Chat / Gemini 可以省略唯一候选的 index。
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, fmt.Errorf("流式 index 必须是整数")
	}
	index, err := number.Int64()
	if err != nil || index < 0 || index > 1<<30 {
		return 0, fmt.Errorf("流式 index 无效: %s", number)
	}
	return int(index), nil
}

func (s *nativeStreamCollector) feed(payload map[string]any) (bool, error) {
	switch s.protocol {
	case "responses":
		if payload["type"] == "response.completed" || payload["type"] == "response.incomplete" {
			s.root = streamMap(payload["response"])
			if s.root == nil {
				return false, fmt.Errorf("Responses 终态缺少 response 对象")
			}
			if raw, exists := s.root["output"]; !exists || (raw == nil && payload["type"] == "response.completed") {
				if err := s.responses.Consume(payload); err != nil {
					return false, err
				}
				output, err := s.responses.Items()
				if err != nil {
					return false, err
				}
				encoded, err := codec.MarshalJSONNoEscape(output)
				if err != nil {
					return false, err
				}
				var items []any
				decoder := json.NewDecoder(strings.NewReader(string(encoded)))
				decoder.UseNumber()
				if err := decoder.Decode(&items); err != nil {
					return false, err
				}
				s.root["output"] = items
			}
			s.terminal = true
			return true, nil
		}
		return false, s.responses.Consume(payload)
	case "claude":
		return s.feedClaude(payload)
	case "openai":
		return false, s.feedChat(payload)
	case "gemini":
		return false, s.feedGemini(payload)
	default:
		return false, fmt.Errorf("不支持汇总 %s 流式响应", s.protocol)
	}
}

func (s *nativeStreamCollector) feedClaude(payload map[string]any) (bool, error) {
	kind, _ := payload["type"].(string)
	if kind == "ping" {
		return false, nil
	}
	if kind == "message_start" {
		if s.root != nil {
			return false, fmt.Errorf("Claude 重复 message_start")
		}
		s.root = streamMap(payload["message"])
		if s.root == nil {
			return false, fmt.Errorf("Claude message_start 缺少 message")
		}
		return false, nil
	}
	if s.root == nil {
		return false, fmt.Errorf("Claude %s 出现在 message_start 之前", kind)
	}
	switch kind {
	case "content_block_start", "content_block_delta", "content_block_stop":
		index, err := streamIndex(payload["index"])
		if err != nil {
			return false, err
		}
		if kind == "content_block_start" {
			if s.blocks[index] != nil {
				return false, fmt.Errorf("Claude 重复内容块 %d", index)
			}
			block, ok := payload["content_block"].(map[string]any)
			if !ok {
				return false, fmt.Errorf("Claude 内容块 %d 缺少对象", index)
			}
			s.blocks[index] = block
			return false, nil
		}
		block := s.blocks[index]
		if block == nil {
			return false, fmt.Errorf("Claude 内容块 %d 尚未开始", index)
		}
		if s.closed[index] {
			return false, fmt.Errorf("Claude 内容块 %d 已结束", index)
		}
		if kind == "content_block_stop" {
			if arguments, ok := s.arguments[index]; ok {
				initial, err := codec.MarshalJSONNoEscape(block["input"])
				if err != nil {
					return false, err
				}
				combined, err := contract.StreamArguments(string(initial), arguments.String(), fmt.Sprint(block["id"]))
				if err != nil {
					return false, err
				}
				input, err := streamObject([]byte(combined))
				if err != nil {
					return false, fmt.Errorf("Claude 工具参数无效: %w", err)
				}
				block["input"] = input
			}
			s.closed[index] = true
			return false, nil
		}
		delta := streamMap(payload["delta"])
		switch delta["type"] {
		case "text_delta", "thinking_delta", "signature_delta":
			field := strings.TrimSuffix(delta["type"].(string), "_delta")
			text, ok := delta[field].(string)
			if !ok {
				return false, fmt.Errorf("Claude %s 缺少字符串", field)
			}
			if err := appendStreamFields(block, map[string]any{field: text}); err != nil {
				return false, err
			}
		case "input_json_delta":
			text, ok := delta["partial_json"].(string)
			if !ok {
				return false, fmt.Errorf("Claude 工具参数增量必须是字符串")
			}
			if s.arguments[index] == nil {
				s.arguments[index] = &strings.Builder{}
			}
			s.arguments[index].WriteString(text)
		case "citations_delta":
			block["citations"] = append(streamArray(block["citations"]), delta["citation"])
		default:
			if name, _ := delta["type"].(string); name == "" {
				return false, fmt.Errorf("Claude 增量缺少有效类型")
			}
			return false, fmt.Errorf("%w：无法无损汇总 Claude 增量 %v", codec.ErrResponseConversion, delta["type"])
		}
	case "message_delta":
		for key, value := range streamMap(payload["delta"]) {
			s.root[key] = value
		}
		usage := cloneStreamMap(streamMap(s.root["usage"]))
		for key, value := range streamMap(payload["usage"]) {
			usage[key] = value
		}
		s.root["usage"] = usage
	case "message_stop":
		for index := range s.blocks {
			if !s.closed[index] {
				return false, fmt.Errorf("Claude 内容块 %d 未结束", index)
			}
		}
		s.terminal = true
		return true, nil
	case "":
		return false, fmt.Errorf("Claude 事件缺少有效类型")
	default:
		return false, fmt.Errorf("%w：无法无损汇总 Claude 事件 %s", codec.ErrResponseConversion, kind)
	}
	return false, nil
}

func (s *nativeStreamCollector) feedChat(payload map[string]any) error {
	if s.root == nil {
		s.root = cloneStreamMap(payload)
		s.root["object"] = "chat.completion"
	}
	if payload["usage"] != nil {
		s.root["usage"] = payload["usage"]
	}
	for _, raw := range streamArray(payload["choices"]) {
		incoming, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("Chat choice 必须是对象")
		}
		index, err := streamIndex(incoming["index"])
		if err != nil {
			return err
		}
		choice := s.choices[index]
		if choice == nil {
			choice = map[string]any{"index": index, "message": map[string]any{"role": "assistant"}}
			s.choices[index] = choice
		}
		message := streamMap(choice["message"])
		for key, value := range streamMap(incoming["delta"]) {
			switch key {
			case "role":
				message[key] = value
			case "tool_calls":
				calls := streamArray(message[key])
				for _, rawCall := range streamArray(value) {
					call := streamMap(rawCall)
					callIndex, err := streamIndex(call["index"])
					if err != nil {
						return err
					}
					// 索引只定位已看到的调用；禁止稀疏索引导致任意长度分配。
					if callIndex > len(calls) {
						return fmt.Errorf("Chat 工具调用 index 跳号: %d", callIndex)
					}
					if callIndex == len(calls) {
						calls = append(calls, map[string]any{})
					}
					target := streamMap(calls[callIndex])
					for field, item := range call {
						if field == "index" {
							continue
						}
						if field == "function" {
							function := cloneStreamMap(streamMap(target[field]))
							if err := appendStreamFields(function, streamMap(item)); err != nil {
								return err
							}
							target[field] = function
						} else {
							target[field] = item
						}
					}
				}
				message[key] = calls
			case "function_call":
				function := cloneStreamMap(streamMap(message[key]))
				if err := appendStreamFields(function, streamMap(value)); err != nil {
					return err
				}
				message[key] = function
			default:
				if err := appendStreamFields(message, map[string]any{key: value}); err != nil {
					return err
				}
			}
		}
		if incoming["finish_reason"] != nil {
			choice["finish_reason"] = incoming["finish_reason"]
		}
		for key, value := range incoming {
			if key == "delta" || key == "index" || key == "finish_reason" || value == nil {
				continue
			}
			if key == "logprobs" {
				merged := cloneStreamMap(streamMap(choice[key]))
				fields, ok := value.(map[string]any)
				if !ok {
					return fmt.Errorf("Chat logprobs 必须是对象")
				}
				for field, part := range fields {
					if sequence, ok := part.([]any); ok {
						merged[field] = append(streamArray(merged[field]), sequence...)
					} else {
						merged[field] = part
					}
				}
				choice[key] = merged
			} else {
				choice[key] = value
			}
		}
	}
	return nil
}

func appendStreamFields(target, delta map[string]any) error {
	for key, value := range delta {
		if value == nil {
			continue
		}
		if text, ok := value.(string); ok {
			if buffer, ok := target[key].(*strings.Builder); ok {
				buffer.WriteString(text)
				continue
			}
			buffer := &strings.Builder{}
			if previous := target[key]; previous != nil {
				prefix, ok := previous.(string)
				if !ok {
					return fmt.Errorf("无法汇总字段 %s 的混合类型", key)
				}
				buffer.WriteString(prefix)
			}
			buffer.WriteString(text)
			target[key] = buffer
		} else {
			if target[key] != nil {
				return fmt.Errorf("%w：无法无损汇总重复的非文本字段 %s", codec.ErrResponseConversion, key)
			}
			target[key] = value
		}
	}
	return nil
}

// 聚合完再移交字符串，避免每个增量复制此前全部内容。
func materializeStreamText(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if buffer, ok := child.(*strings.Builder); ok {
				value[key] = buffer.String()
			} else {
				materializeStreamText(child)
			}
		}
	case []any:
		for _, child := range value {
			materializeStreamText(child)
		}
	}
}

func (s *nativeStreamCollector) feedGemini(payload map[string]any) error {
	if s.root == nil {
		s.root = cloneStreamMap(payload)
	}
	for key, value := range payload {
		if key != "candidates" {
			s.root[key] = value
		}
	}
	for _, raw := range streamArray(payload["candidates"]) {
		candidate, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("Gemini candidate 必须是对象")
		}
		index, err := streamIndex(candidate["index"])
		if err != nil {
			return err
		}
		target := s.choices[index]
		if target == nil {
			target = make(map[string]any)
			s.choices[index] = target
		}
		for key, value := range candidate {
			if key == "content" {
				content := cloneStreamMap(streamMap(value))
				parts := append(streamArray(streamMap(target[key])["parts"]), streamArray(content["parts"])...)
				content["parts"] = parts
				target[key] = content
			} else {
				target[key] = value
			}
		}
	}
	return nil
}

func (s *nativeStreamCollector) completed() bool {
	if s.protocol != "openai" && s.protocol != "gemini" {
		return s.terminal
	}
	if len(s.choices) == 0 {
		return false
	}
	field := "finish_reason"
	if s.protocol == "gemini" {
		field = "finishReason"
	}
	for _, choice := range s.choices {
		if reason, ok := choice[field].(string); !ok || reason == "" {
			return false
		}
	}
	return true
}

func (s *nativeStreamCollector) result() (map[string]any, error) {
	if s.root == nil {
		return nil, fmt.Errorf("上游没有可汇总的响应")
	}
	field, entries := "", s.choices
	switch s.protocol {
	case "claude":
		field, entries = "content", s.blocks
	case "openai":
		field = "choices"
	case "gemini":
		field = "candidates"
	}
	if field != "" {
		indices := make([]int, 0, len(entries))
		for index := range entries {
			indices = append(indices, index)
		}
		sort.Ints(indices)
		ordered := make([]any, 0, len(indices))
		for _, index := range indices {
			ordered = append(ordered, entries[index])
		}
		s.root[field] = ordered
	}
	return s.root, nil
}
