package messages

import (
	"testing"

	"insistanan/api-proxy/internal/protocol/providers"
)

func TestReasoningCapture_DisabledOrOversized(t *testing.T) {
	ctx := &Context{}
	block := map[string]any{"content_block": map[string]any{"type": "tool_use", "id": "a", "name": "b"}}
	ctx.captureReasoningContext(block)
	ctx.captureText(&ctx.ResponseText, "hello")
	if ctx.ToolCalls != nil || ctx.ResponseText.Cap() != 0 {
		t.Fatal("未绑定缓存时仍采集了正文")
	}
	ctx.ReasoningCache = providers.NewReasoningCache()
	t.Cleanup(func() {
		if err := ctx.ReasoningCache.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx.ReasoningScope = "scope"
	ctx.captureReasoningContext(block)
	ctx.captureText(&ctx.ResponseText, "hello")
	ctx.captureText(&ctx.Reasoning, "thinking")
	if ctx.ToolCalls[0].ID != "a" || ctx.Reasoning.Len() == 0 {
		t.Fatal("预算内未采集")
	}
	ctx.reasoningCaptureBytes = providers.MaxReasoningCacheEntryBytes - 1
	ctx.captureTool(0, "", "", "{}")
	ctx.captureReasoningContext(block)
	if ctx.ToolCalls != nil || ctx.ResponseText.Cap() != 0 || ctx.Reasoning.Cap() != 0 || !ctx.reasoningCaptureDisabled {
		t.Fatal("超限后未释放缓冲或重新开始采集")
	}
	if err := ctx.cacheClaudeReasoning(t.Context()); err != nil {
		t.Fatal(err)
	}
}
