// OpenAI 流式响应脚手架与工具增量辅助，状态机仍在 chat_stream.go。
package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
	"io"
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

// HandleStreamResponseCtx 处理流式响应（支持客户端断连中止）。
// 协议转换逻辑在 chat_stream.go 的 chatToClaudeStreamState；本函数只负责
// streamPump 脚手架（事件/错误双通道、断连中止、SSE scanner）与状态机驱动。
func (p *OpenAIProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	pump := newStreamPump(ctx)
	eventChan, errChan := pump.eventChan, pump.errChan

	go func() {
		defer close(eventChan)
		defer close(errChan)
		defer codec.BindStreamBody(ctx, body)()

		send := pump.send
		fail := pump.fail

		state := newChatToClaudeStreamState()
		state.hideReasoning = p.hideReasoning
		state.parseEmbeddedReasoning = p.parseEmbeddedReasoning
		state.reasoningScope = p.reasoningScope
		scanner := pump.newScanner(body)

		for scanner.Scan() {
			line, err := scanner.DataLine()
			if err != nil {
				fail(err)
				return
			}
			events := state.ProcessLine(line)
			// 先登记总量再发事件，消费端处理 message_delta 时已能读到同一轮的值。
			p.store(state.streamUsage.InputTotalTokens)
			for _, event := range events {
				if !send(event) {
					return
				}
			}
			// [DONE] 已完成收尾，立即关闭上游；不能等 EOF 再发一次终止事件。
			if state.messageStopEmitted {
				p.rememberStreamReasoning(state)
				return
			}
			if state.Failed() || state.doneSeen {
				break
			}
		}
		if state.Failed() {
			// 上游错误事件：经 errChan 交给消费端统一写 error 事件并补协议终止序列，
			// 生产端不再伪造 message_stop。
			fail(state.streamError)
			return
		}
		if !pump.finishRead(state.Completed(), scanner.Err()) {
			return
		}
		for _, event := range state.Finish() {
			if !send(event) {
				return
			}
		}
		if state.Failed() {
			fail(state.streamError)
		} else {
			p.rememberStreamReasoning(state)
		}
	}()

	return eventChan, errChan, nil
}

// ToolCallAccumulator 工具调用累加器（Chat / Responses 上游流共用）。
type ToolCallAccumulator struct {
	ID                 string
	Name               string
	Arguments          string
	BlockIndex         int
	Started            bool
	StartEventEmitted  bool
	EmittedArgumentLen int
}

func buildOpenAIMessageDeltaEvent(stopReason string, usage types.Usage, hasUsage bool) string {
	// Cache fields are emitted for both the admin stream collector and the Anthropic client.
	// The client adds cache_read/cache_creation back when sizing the context window. That
	// addition is only correct because
	// normalizeOpenAIUsage has already reduced input_tokens to the uncached remainder --
	// the two must stay in lockstep: re-introducing total-style input_tokens here would
	// restore the double-count. Which client is on the other end is not knowable here, so do
	// not re-introduce a vendor name in this comment.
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
	return sse.Event{Name: "message_delta", Payload: sse.ClaudeMessageDelta{
		Type:  "message_delta",
		Delta: sse.ClaudeStopDelta{StopReason: stopReason},
		Usage: usageMap,
	}}.Encode()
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
	for _, r := range []rune(trimmed) {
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
	return []string{
		sse.Event{Name: "content_block_start", Payload: sse.ClaudeContentBlockStart{
			Type: "content_block_start", Index: index,
			ContentBlock: sse.ClaudeToolUseBlock{Type: "tool_use", ID: id, Name: name, Input: map[string]interface{}{}},
		}}.Encode(),
		sse.Event{Name: "content_block_delta", Payload: sse.ClaudeContentBlockDelta{
			Type: "content_block_delta", Index: index,
			Delta: sse.ClaudeInputJSONDelta{Type: "input_json_delta", PartialJSON: string(inputJSON)},
		}}.Encode(),
		sse.Event{Name: "content_block_stop", Payload: sse.ClaudeContentBlockStop{
			Type: "content_block_stop", Index: index,
		}}.Encode(),
	}
}

// 辅助函数

func (p *OpenAIProvider) rememberStreamReasoning(state *chatToClaudeStreamState) {
	if state.reasoningDeltaBuffer.Len() == 0 {
		return
	}
	p.cacheLease.Store(func() {
		storeReasoningForAssistantMessage(types.OpenAIMessage{Role: "assistant", Content: state.assistantTextBuffer.String(), ToolCalls: snapshotChatAssistantToolCalls(state.assistantToolCalls)}, state.reasoningDeltaBuffer.String(), p.reasoningScope)
	})
}
