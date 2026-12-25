package togemini

import (
	"fmt"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

var chatReasoningFields = [...]string{"reasoning_content", "reasoning", "thinking"}

func (s *Stream) feedChat(root gjson.Result) ([]types.GeminiStreamChunk, error) {
	var chunks []types.GeminiStreamChunk
	firstChoice, choiceCount := contract.FirstArrayItem(root.Get("choices"))
	if choiceCount > 1 {
		return nil, fmt.Errorf("Chat 转 Gemini 不支持多个 choice")
	}
	if index := firstChoice.Get("index"); index.Exists() && index.Raw != "0" {
		return nil, contract.CandidateIndexError(index, "Chat 转 Gemini")
	}
	metadata, err := s.updateUsage(root.Get("usage"))
	if err != nil {
		return nil, err
	}
	// 完成后的包只更新用量，不再交付重复内容或工具。
	if s.stopReason != "" {
		return appendUsageChunk(nil, metadata), nil
	}
	parts, err := s.tools.feedRoot("openai", root)
	if err != nil {
		return nil, err
	}
	if choiceCount == 1 {
		if !firstChoice.IsObject() {
			return nil, fmt.Errorf("%w：Chat 流式 choice 必须是对象", codec.ErrInvalidEvent)
		}
		delta := firstChoice.Get("delta")
		if delta.IsObject() {
			s.messageSeen = true
		}
		thought, err := chatReasoning(delta)
		if err != nil {
			return nil, err
		}
		if thought != "" {
			parts = append(parts, types.GeminiPart{Text: thought, Thought: true})
		}
		if content := delta.Get("content").String(); content != "" {
			parts = append(parts, types.GeminiPart{Text: content})
		}
		if reason := firstChoice.Get("finish_reason"); reason.Type != gjson.Null && (reason.Type != gjson.String || reason.Str != "") {
			completion, err := contract.StreamFinish("openai", reason)
			if err != nil {
				return nil, err
			}
			s.stopReason = completion.GeminiFinishReason()
		}
	}
	return appendContentChunk(appendUsageChunk(chunks, metadata), parts), nil
}

func chatReasoning(message gjson.Result) (string, error) {
	var thought string
	seen := false
	for _, field := range chatReasoningFields {
		value := message.Get(field)
		if !value.Exists() || value.Type == gjson.Null {
			continue
		}
		if value.Type != gjson.String || seen {
			return "", contract.Unsupported("Chat 推理字段无法转换为 Gemini thought")
		}
		thought, seen = value.String(), true
	}
	return thought, nil
}

func chatReasoningFromMap(message map[string]interface{}) (string, error) {
	var thought string
	seen := false
	for _, field := range chatReasoningFields {
		value, exists := message[field]
		if !exists || value == nil {
			continue
		}
		text, ok := value.(string)
		if !ok || seen {
			return "", contract.Unsupported("Chat 推理字段无法转换为 Gemini thought")
		}
		thought, seen = text, true
	}
	return thought, nil
}
