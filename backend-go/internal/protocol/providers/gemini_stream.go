package providers

import (
	"context"
	"insistanan/api-proxy/internal/protocol/codec"
	"io"
)

// HandleStreamResponseCtx 处理流式响应（支持客户端断连中止）。
// 协议转换逻辑在 gemini_claude_stream.go 的 geminiToClaudeStreamState；本函数
// 只负责 streamPump 脚手架（事件/错误双通道、断连中止、SSE scanner）与状态机驱动。
func (p *GeminiProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	pump := newStreamPump(ctx)
	eventChan, errChan := pump.eventChan, pump.errChan

	go func() {
		defer close(eventChan)
		defer close(errChan)
		defer codec.BindStreamBody(ctx, body)()

		send := pump.send
		fail := pump.fail

		state := newGeminiToClaudeStreamState()
		scanner := pump.newScanner(body)

		for scanner.Scan() {
			line, err := scanner.DataLine()
			if err != nil {
				fail(err)
				return
			}
			if payload, isData := codec.ParseSSEDataLine(line); isData && payload == codec.SSEDoneMarker {
				break
			}
			jsonStr, isData := parseGeminiSSEDataLine(line)
			if !isData {
				continue
			}
			events := state.ProcessChunk(jsonStr)
			// 先登记总量再发事件，消费端处理 message_delta 时已能读到同一轮的值。
			p.store(state.usageInputTotal)
			for _, event := range events {
				if !send(event) {
					return
				}
			}
			if state.streamError != nil {
				break
			}
		}
		if state.streamError != nil {
			fail(state.streamError)
			return
		}
		if !pump.finishRead(state.pendingStopReason != "", scanner.Err()) {
			return
		}
		if len(state.shadowParts) > 0 && p.persistShadow != nil {
			if err := p.persistShadow(GeminiShadowTurn{AssistantContent: map[string]interface{}{"parts": state.shadowParts}, ToolCalls: state.shadowToolCalls}); err != nil {
				fail(err)
				return
			}
		}
		for _, event := range state.Finish() {
			if !send(event) {
				return
			}
		}

	}()

	return eventChan, errChan, nil
}
