// OpenAI 流式响应脚手架与工具增量辅助，状态机仍在 chat_stream.go。
package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

func (p *OpenAIProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	return startStream(ctx, body, func(pump *streamPump, scanner *codec.SSEEventReader) {
		state := newChatToClaudeStreamState()
		state.hideReasoning = p.hideReasoning
		state.parseEmbeddedReasoning = p.parseEmbeddedReasoning
		if p.reasoningCache != nil && p.reasoningScope != "" {
			state.capture = &chatReasoningCapture{}
		}
		if !pump.read(scanner, func(_ codec.SSEEvent, line string) streamStep {
			events := state.ProcessLine(line)
			p.store(state.streamUsage.InputTotalTokens)
			if !pump.sendAll(events) {
				return streamDone
			}
			if state.messageStopEmitted {
				p.rememberStreamReasoning(state)
				return streamDone
			}
			if state.Failed() || state.doneSeen {
				return streamFinish
			}
			return streamNext
		}) {
			return
		}
		if state.Failed() {
			pump.fail(state.streamError)
			return
		}
		if !pump.finishRead(state.Completed(), scanner.Err()) || !pump.sendAll(state.Finish()) {
			return
		}
		if state.Failed() {
			pump.fail(state.streamError)
		} else {
			p.rememberStreamReasoning(state)
		}
	})
}

// Chat 与 Responses 进入这里前已将输入用量扣成未缓存余量。
func claudeDeltaWithOpenAIUsage(stopReason string, usage types.Usage, hasUsage bool) string {
	usageMap := map[string]interface{}{
		"output_tokens": usage.OutputTokens,
	}
	if hasUsage {
		if usage.InputTokens > 0 {
			usageMap["input_tokens"] = usage.InputTokens
		}
		if usage.CacheCreationInputTokens > 0 {
			usageMap["cache_creation_input_tokens"] = usage.CacheCreationInputTokens
		}
		if usage.CacheReadInputTokens > 0 {
			usageMap["cache_read_input_tokens"] = usage.CacheReadInputTokens
			usageMap["input_tokens_details"] = map[string]interface{}{
				"cached_tokens": usage.CacheReadInputTokens,
			}
		}
		if usage.CacheCreation5mInputTokens > 0 {
			usageMap["cache_creation_5m_input_tokens"] = usage.CacheCreation5mInputTokens
		}
		if usage.CacheCreation1hInputTokens > 0 {
			usageMap["cache_creation_1h_input_tokens"] = usage.CacheCreation1hInputTokens
		}
		if usage.CacheTTL != "" {
			usageMap["cache_ttl"] = usage.CacheTTL
		}
	}
	return sse.ClaudeFinish(stopReason, usageMap)
}

func shouldFlushOpenAITextDelta(buffer string, latest string) bool {
	if len(buffer) >= 96 {
		return true
	}
	if strings.Contains(latest, "\n") {
		return true
	}
	trimmed := strings.TrimSpace(buffer)
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		switch r {
		case '。', '！', '？', '；', '：', '.', '!', '?', ';', ':':
			return true
		}
	}
	return false
}

// processToolUsePart 处理工具使用部分
func processToolUsePart(id, name string, input interface{}, index int) []string {
	// input 恒来自上游 JSON 解码结果或已校验的 JSON 文本，序列化不可能失败；
	// 失败只能是代码缺陷，显式失败，绝不静默下发空参数。
	inputJSON, err := json.Marshal(input)
	if err != nil {
		panic(fmt.Sprintf("tool_use input 序列化失败: %v", err))
	}
	return claudeToolEvents(index, id, name, string(inputJSON))
}

func (p *OpenAIProvider) rememberStreamReasoning(state *chatToClaudeStreamState) {
	capture := state.capture
	if capture == nil || capture.reasoning.Len() == 0 {
		return
	}
	p.cacheLease.Store(func() {
		message := types.OpenAIMessage{Role: "assistant", Content: capture.text.String(), ToolCalls: capture.toolCalls}
		p.reasoningCache.StoreAssistantMessage(message, capture.reasoning.String(), p.reasoningScope)
	})
}
