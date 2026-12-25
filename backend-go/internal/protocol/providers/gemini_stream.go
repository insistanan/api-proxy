package providers

import (
	"context"
	"io"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

func (p *GeminiProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	return startStream(ctx, body, func(pump *streamPump, scanner *codec.SSEEventReader) {
		state := newGeminiToClaudeStreamState()
		if !pump.read(scanner, func(_ codec.SSEEvent, line string) streamStep {
			if line == codec.SSEDataLinePrefix+codec.SSEDoneMarker {
				return streamFinish
			}
			jsonStr, isData := codec.SSEDataJSON(strings.TrimSpace(line))
			if !isData {
				return streamNext
			}
			events := state.ProcessChunk(jsonStr)
			p.store(state.usageInputTotal)
			if !pump.sendAll(events) {
				return streamDone
			}
			if state.streamError != nil {
				return streamFinish
			}
			return streamNext
		}) {
			return
		}
		if state.streamError != nil {
			pump.fail(state.streamError)
			return
		}
		if !pump.finishRead(state.pendingStopReason != "", scanner.Err()) {
			return
		}
		if len(state.shadowParts) > 0 && p.persistShadow != nil {
			if err := p.persistShadow(GeminiShadowTurn{AssistantContent: map[string]interface{}{"parts": state.shadowParts}, ToolCalls: state.shadowToolCalls}); err != nil {
				pump.fail(err)
				return
			}
		}
		pump.sendAll(state.Finish())
	})
}
