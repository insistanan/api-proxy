package togemini

import (
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

func (s *Stream) feedClaude(root gjson.Result) ([]types.GeminiStreamChunk, error) {
	parts, err := s.tools.feedRoot("claude", root)
	if err != nil {
		return nil, err
	}
	usage := root.Get("usage")
	switch root.Get("type").String() {
	case "message_start":
		usage = root.Get("message.usage")
	case "content_block_start":
		block := root.Get("content_block")
		switch block.Get("type").String() {
		case "text":
			parts = append(parts, types.GeminiPart{Text: block.Get("text").String()})
		case "thinking":
			parts = append(parts, types.GeminiPart{Text: block.Get("thinking").String(), Thought: true})
		}
	case "content_block_delta":
		delta := root.Get("delta")
		switch delta.Get("type").String() {
		case "text_delta":
			parts = append(parts, types.GeminiPart{Text: delta.Get("text").String()})
		case "thinking_delta":
			parts = append(parts, types.GeminiPart{Text: delta.Get("thinking").String(), Thought: true})
		}
	case "message_delta":
		if reason := root.Get("delta.stop_reason"); reason.Type != gjson.Null {
			completion, err := contract.StreamFinish("claude", reason)
			if err != nil {
				return nil, err
			}
			s.stopReason = completion.GeminiFinishReason()
		}
	case "message_stop":
		s.terminated = true
	}
	metadata, err := s.updateUsage(usage)
	if err != nil {
		return nil, err
	}
	return appendUsageChunk(appendContentChunk(nil, parts), metadata), nil
}
