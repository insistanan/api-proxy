package togemini

import (
	"fmt"
	"maps"
	"slices"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

type geminiStreamCall struct {
	contract.ToolCallBuffer
	initial string
}

// StreamTools 按上游 block/tool index 累积工具，完整校验后才交付 functionCall。
// 用量与终态由 Stream 管理；HTTP 读取、取消和写出由 API 入口负责。
type StreamTools struct{ calls map[int]*geminiStreamCall }

func (s *StreamTools) Feed(protocol string, payload []byte) ([]types.GeminiPart, error) {
	if err := contract.ResponseContent(protocol, payload); err != nil {
		return nil, err
	}
	if s.calls == nil {
		s.calls = make(map[int]*geminiStreamCall)
	}
	root := gjson.ParseBytes(payload)
	if root.Get("content_block.type").String() == "redacted_thinking" {
		return nil, contract.Unsupported("Gemini 无法表示 Claude redacted_thinking")
	}
	if protocol == "claude" {
		index := int(root.Get("index").Int())
		switch root.Get("type").String() {
		case "content_block_start":
			block := root.Get("content_block")
			if block.Get("type").String() == "tool_use" {
				s.calls[index] = &geminiStreamCall{ToolCallBuffer: contract.ToolCallBuffer{CallID: block.Get("id").String(), Name: block.Get("name").String()}, initial: block.Get("input").Raw}
			}
		case "content_block_delta":
			if call := s.calls[index]; call != nil {
				call.Arguments.WriteString(root.Get("delta.partial_json").String())
			}
		case "content_block_stop":
			if _, exists := s.calls[index]; exists {
				return s.finish([]int{index})
			}
		case "message_stop":
			if len(s.calls) > 0 {
				return nil, fmt.Errorf("Claude 流结束时工具块尚未关闭")
			}
		}
		return nil, nil
	}
	choices := root.Get("choices").Array()
	if len(choices) > 1 {
		return nil, fmt.Errorf("Chat → Gemini 流只支持一个候选")
	}
	for _, choice := range choices {
		if choice.Get("index").Int() != 0 {
			return nil, fmt.Errorf("Chat → Gemini 出现额外候选")
		}
		for _, delta := range choice.Get("delta.tool_calls").Array() {
			index := int(delta.Get("index").Int())
			call := s.calls[index]
			if call == nil {
				call = &geminiStreamCall{}
				s.calls[index] = call
			}
			call.SetIdentity(delta.Get("id").String(), "")
			call.AppendChatFragments(delta.Get("function.name").String(), delta.Get("function.arguments").String())
		}
		if choice.Get("finish_reason").String() != "" {
			return s.finish(slices.Sorted(maps.Keys(s.calls)))
		}
	}
	return nil, nil
}

func (s *StreamTools) finish(indices []int) ([]types.GeminiPart, error) {
	parts := make([]types.GeminiPart, 0, len(indices))
	for _, index := range indices {
		call := s.calls[index]
		if call.CallID == "" || call.Name == "" {
			return nil, fmt.Errorf("上游工具调用缺少 ID 或 name")
		}
		arguments, err := contract.StreamArguments(call.initial, call.Arguments.String(), call.CallID)
		if err != nil {
			return nil, err
		}
		parsed, err := contract.Arguments(arguments, call.CallID)
		if err != nil {
			return nil, err
		}
		parts = append(parts, types.GeminiPart{FunctionCall: &types.GeminiFunctionCall{ID: call.CallID, Name: call.Name, Args: parsed}})
		delete(s.calls, index)
	}
	return parts, nil
}

func (s *StreamTools) CheckComplete() error {
	if len(s.calls) != 0 {
		return fmt.Errorf("上游流结束时仍有未完成工具参数")
	}
	return nil
}
