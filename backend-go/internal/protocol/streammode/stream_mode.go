package streammode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
)

var (
	rawTrueBytes                 = []byte("true")
	rawFalseBytes                = []byte("false")
	rawStreamOptionsIncludeUsage = []byte(`{"include_usage":true}`)
)

func streamObject(body []byte) (map[string]any, error) {
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if !json.Valid(body) {
		return nil, fmt.Errorf("上游载荷不是有效 JSON")
	}
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, fmt.Errorf("上游载荷必须是 JSON 对象")
	}
	return value, nil
}

// SetUpstreamRequestStream 在协议转换之后覆盖传输参数，Gemini 的方式由端点决定。
func SetUpstreamRequestStream(body []byte, protocol string, stream bool) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("上游载荷不是有效 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil, fmt.Errorf("上游载荷必须是 JSON 对象")
	}
	editor := codec.NewRawObjectEditorFromRoot(body, root)
	if protocol == "gemini" {
		editor.Delete("stream")
	} else if stream {
		if cur, ok := editor.Get("stream"); !ok || cur.Type != gjson.True {
			editor.SetRaw("stream", rawTrueBytes)
		}
	} else {
		if cur, ok := editor.Get("stream"); !ok || cur.Type != gjson.False {
			editor.SetRaw("stream", rawFalseBytes)
		}
	}
	if protocol == "openai" {
		if stream {
			opt, ok := editor.Get("stream_options")
			if ok && opt.IsObject() {
				if inc := opt.Get("include_usage"); !inc.Exists() || inc.Type != gjson.True {
					updated, err := sjson.SetBytes([]byte(opt.Raw), "include_usage", true)
					if err != nil {
						return nil, err
					}
					editor.SetRaw("stream_options", updated)
				}
			} else {
				editor.SetRaw("stream_options", rawStreamOptionsIncludeUsage)
			}
		} else {
			editor.Delete("stream_options")
		}
	}
	return editor.Bytes(), nil
}

// ResponseJSONToSSE 只重建同一上游协议的传输形式，字段仍交给原有转换与交付链路。
func ResponseJSONToSSE(protocol string, body []byte) ([]byte, error) {
	payload, err := streamObject(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", codec.ErrInvalidResponse, err)
	}
	if err := validateNativeStreamPayload(protocol, payload, body); err != nil {
		return nil, contract.ResponseValidationError(codec.ErrInvalidResponse, err)
	}
	var output bytes.Buffer
	emit := func(name string, value any) error {
		encoded, err := codec.MarshalJSONNoEscape(value)
		if err != nil {
			return err
		}
		if name != "" {
			output.WriteString("event: " + name + "\n")
		}
		output.WriteString("data: ")
		output.Write(encoded)
		output.WriteString("\n\n")
		return nil
	}
	switch protocol {
	case "claude":
		if err := emitClaudeJSONStream(payload, emit); err != nil {
			return nil, err
		}
	case "openai":
		if err := emitOpenAIJSONStream(payload, emit, &output); err != nil {
			return nil, err
		}
	case "gemini":
		if err := emit("", payload); err != nil {
			return nil, err
		}
	case "responses":
		if err := emitResponsesJSONStream(payload, emit); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("不支持转换 %s 的流式方式", protocol)
	}
	return output.Bytes(), nil
}

func emitClaudeJSONStream(payload map[string]any, emit func(string, any) error) error {
	message := cloneStreamMap(payload)
	message["content"], message["stop_reason"], message["stop_sequence"] = []any{}, nil, nil
	if err := emit("message_start", map[string]any{"type": "message_start", "message": message}); err != nil {
		return err
	}
	for index, raw := range streamArray(payload["content"]) {
		block, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("Claude content[%d] 必须是对象", index)
		}
		start := cloneStreamMap(block)
		var deltas []map[string]any
		switch block["type"] {
		case "text":
			start["text"] = ""
			deltas = append(deltas, map[string]any{"type": "text_delta", "text": block["text"]})
		case "thinking":
			start["thinking"] = ""
			delete(start, "signature")
			deltas = append(deltas, map[string]any{"type": "thinking_delta", "thinking": block["thinking"]})
			if signature, ok := block["signature"].(string); ok && signature != "" {
				deltas = append(deltas, map[string]any{"type": "signature_delta", "signature": signature})
			}
		case "tool_use", "server_tool_use":
			start["input"] = map[string]any{}
			input, err := codec.MarshalJSONNoEscape(block["input"])
			if err != nil {
				return err
			}
			deltas = append(deltas, map[string]any{"type": "input_json_delta", "partial_json": string(input)})
		}
		if err := emit("content_block_start", map[string]any{"type": "content_block_start", "index": index, "content_block": start}); err != nil {
			return err
		}
		for _, delta := range deltas {
			if err := emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": index, "delta": delta}); err != nil {
				return err
			}
		}
		if err := emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": index}); err != nil {
			return err
		}
	}
	if err := emit("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": payload["stop_reason"], "stop_sequence": payload["stop_sequence"]}, "usage": payload["usage"]}); err != nil {
		return err
	}
	return emit("message_stop", map[string]any{"type": "message_stop"})
}

func emitOpenAIJSONStream(payload map[string]any, emit func(string, any) error, output *bytes.Buffer) error {
	chunk := cloneStreamMap(payload)
	chunk["object"] = "chat.completion.chunk"
	delete(chunk, "usage")
	choices := streamArray(payload["choices"])
	var deltas, stops []any
	for _, raw := range choices {
		choice, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("Chat choice 必须是对象")
		}
		delta := cloneStreamMap(streamMap(choice["message"]))
		if calls, ok := delta["tool_calls"].([]any); ok {
			for index, rawCall := range calls {
				call := cloneStreamMap(streamMap(rawCall))
				call["index"] = index
				calls[index] = call
			}
		}
		chunkChoice := cloneStreamMap(choice)
		delete(chunkChoice, "message")
		chunkChoice["delta"], chunkChoice["finish_reason"] = delta, nil
		deltas = append(deltas, chunkChoice)
		stops = append(stops, map[string]any{"index": choice["index"], "delta": map[string]any{}, "finish_reason": choice["finish_reason"]})
	}
	chunk["choices"] = deltas
	if err := emit("", chunk); err != nil {
		return err
	}
	chunk["choices"] = stops
	if err := emit("", chunk); err != nil {
		return err
	}
	if payload["usage"] != nil {
		chunk["choices"], chunk["usage"] = []any{}, payload["usage"]
		if err := emit("", chunk); err != nil {
			return err
		}
	}
	output.WriteString("data: [DONE]\n\n")
	return nil
}

// 同协议转换保留原生扩展，只校验结构和完成证据；跨协议能力由后续转换器检查。
func validateNativeStreamPayload(protocol string, payload map[string]any, body []byte) error {
	if payload["error"] != nil {
		return &codec.ResponseEnvelopeError{Payload: body, Err: fmt.Errorf("上游返回错误: %s", utils.TruncateErrorPayload(string(body)))}
	}
	checkFinish := func(value any) error {
		reason, ok := value.(string)
		if !ok || reason == "" {
			return fmt.Errorf("上游 %s 缺少结束原因", protocol)
		}
		_, err := contract.Finish(protocol, reason)
		return err
	}
	switch protocol {
	case "claude":
		if _, ok := payload["content"].([]any); !ok {
			return fmt.Errorf("Claude 缺少 content 数组")
		}
		for _, raw := range streamArray(payload["content"]) {
			block, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("Claude content 必须是对象")
			}
			if block["type"] == "tool_use" || block["type"] == "server_tool_use" {
				input, err := codec.MarshalJSONNoEscape(block["input"])
				if err != nil {
					return err
				}
				if err := contract.ValidateArguments(string(input), fmt.Sprint(block["id"])); err != nil {
					return err
				}
			}
		}
		return checkFinish(payload["stop_reason"])
	case "openai", "gemini":
		field, finish := "choices", "finish_reason"
		if protocol == "gemini" {
			field, finish = "candidates", "finishReason"
		}
		choices, ok := payload[field].([]any)
		if !ok || len(choices) == 0 {
			return fmt.Errorf("上游 %s 缺少 %s", protocol, field)
		}
		for _, raw := range choices {
			choice, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("上游 %s 候选必须是对象", protocol)
			}
			if protocol == "openai" && streamMap(choice["message"]) == nil {
				return fmt.Errorf("Chat 缺少 message")
			}
			if protocol == "openai" {
				message := streamMap(choice["message"])
				for _, raw := range streamArray(message["tool_calls"]) {
					call := streamMap(raw)
					if call == nil {
						return fmt.Errorf("Chat tool_call 必须是对象")
					}
					if call["type"] == "function" || call["function"] != nil {
						arguments, ok := streamMap(call["function"])["arguments"].(string)
						if !ok {
							return fmt.Errorf("Chat 工具参数必须是字符串")
						}
						if err := contract.ValidateArguments(arguments, fmt.Sprint(call["id"])); err != nil {
							return err
						}
					}
				}
			}
			if err := checkFinish(choice[finish]); err != nil {
				return err
			}
		}
	case "responses":
		status, _ := payload["status"].(string)
		if status != "completed" && status != "incomplete" {
			return fmt.Errorf("Responses 缺少终态: %s", status)
		}
		if _, ok := payload["output"].([]any); !ok {
			return fmt.Errorf("Responses 缺少 output 数组")
		}
	default:
		return fmt.Errorf("不支持上游协议 %s", protocol)
	}
	return nil
}

func cloneStreamMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return maps.Clone(value)
}

func streamMap(value any) map[string]any { result, _ := value.(map[string]any); return result }
func streamArray(value any) []any        { result, _ := value.([]any); return result }
