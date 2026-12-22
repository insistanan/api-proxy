package togemini

import (
	"fmt"
	"maps"
	"slices"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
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
	return s.feedRoot(protocol, gjson.ParseBytes(payload))
}

func (s *StreamTools) feedRoot(protocol string, root gjson.Result) ([]types.GeminiPart, error) {
	if err := contract.ResponseContentResult(protocol, root); err != nil {
		return nil, err
	}
	if s.calls == nil {
		s.calls = make(map[int]*geminiStreamCall)
	}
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
				return nil, fmt.Errorf("%w：Claude 流结束时工具块尚未关闭", codec.ErrInvalidEvent)
			}
		}
		return nil, nil
	}
	choices := root.Get("choices")
	choiceCount := 0
	var firstChoice gjson.Result
	choices.ForEach(func(_, choice gjson.Result) bool {
		choiceCount++
		if choiceCount == 1 {
			firstChoice = choice
			return true
		}
		return false
	})
	if choiceCount > 1 {
		return nil, fmt.Errorf("Chat → Gemini 流只支持一个候选")
	}
	if choiceCount == 1 {
		if firstChoice.Get("index").Int() != 0 {
			return nil, fmt.Errorf("Chat → Gemini 出现额外候选")
		}
		firstChoice.Get("delta.tool_calls").ForEach(func(_, delta gjson.Result) bool {
			index := int(delta.Get("index").Int())
			call := s.calls[index]
			if call == nil {
				call = &geminiStreamCall{}
				s.calls[index] = call
			}
			call.SetIdentity(delta.Get("id").String(), "")
			call.AppendChatFragments(delta.Get("function.name").String(), delta.Get("function.arguments").String())
			return true
		})
		if firstChoice.Get("finish_reason").String() != "" {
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
			return nil, fmt.Errorf("%w：上游工具调用缺少 ID 或 name", codec.ErrInvalidEvent)
		}
		arguments, err := contract.StreamArguments(call.initial, call.Arguments.String(), call.CallID)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
		}
		parsed, err := contract.Arguments(arguments, call.CallID)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
		}
		parts = append(parts, types.GeminiPart{FunctionCall: &types.GeminiFunctionCall{ID: call.CallID, Name: call.Name, Args: parsed}})
		delete(s.calls, index)
	}
	return parts, nil
}

func (s *StreamTools) CheckComplete() error {
	if len(s.calls) != 0 {
		return fmt.Errorf("%w：上游流结束时仍有未完成工具参数", codec.ErrInvalidEvent)
	}
	return nil
}
