package messages

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"sort"

	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
)

func (ctx *Context) canCaptureReasoning() bool {
	return ctx != nil && ctx.ReasoningCache != nil && ctx.ReasoningScope != "" && !ctx.reasoningCaptureDisabled
}

func (ctx *Context) consumeReasoningBudget(delta int) bool {
	if !ctx.canCaptureReasoning() {
		return false
	}
	if delta <= providers.MaxReasoningCacheEntryBytes-ctx.reasoningCaptureBytes {
		ctx.reasoningCaptureBytes += delta
		return true
	}
	// 辅助缓存不能截断后登记，也不能影响交付和安全校验。Reset 会保留底层数组。
	ctx.reasoningCaptureDisabled = true
	ctx.ResponseText, ctx.Reasoning = bytes.Buffer{}, bytes.Buffer{}
	ctx.ToolCalls = nil
	log.Printf("[Reasoning-Capture] 单轮采集超过缓存容量，已跳过本轮推理缓存")
	return false
}

func (ctx *Context) captureText(dst *bytes.Buffer, value string) {
	if value != "" && ctx.consumeReasoningBudget(len(value)) {
		dst.WriteString(value)
	}
}

func (ctx *Context) captureTool(index int, id, name, fragment string) {
	call := ctx.ToolCalls[index]
	size := len(id) + len(name) + len(fragment)
	if call == nil {
		// 空参数的独立索引也会分配 map 条目、调用对象及最终内容块。
		size += providers.ReasoningToolOverhead
	}
	if !ctx.consumeReasoningBudget(size) {
		return
	}
	if call == nil {
		if ctx.ToolCalls == nil {
			ctx.ToolCalls = make(map[int]*StreamToolCall)
		}
		call = &StreamToolCall{}
		ctx.ToolCalls[index] = call
	}
	if id != "" {
		call.ID = id
	}
	if name != "" {
		call.Name = name
	}
	call.Arguments.WriteString(fragment)
}

func (ctx *Context) captureReasoningContext(data map[string]any) {
	if !ctx.canCaptureReasoning() {
		return
	}
	index, _ := data["index"].(float64)
	if block, ok := data["content_block"].(map[string]any); ok {
		switch block["type"] {
		case "thinking":
			value, _ := block["thinking"].(string)
			ctx.captureText(&ctx.Reasoning, value)
		case "text":
			value, _ := block["text"].(string)
			ctx.captureText(&ctx.ResponseText, value)
		case "tool_use":
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			ctx.captureTool(int(index), id, name, "")
		}
	}
	delta, _ := data["delta"].(map[string]any)
	switch delta["type"] {
	case "thinking_delta":
		value, _ := delta["thinking"].(string)
		ctx.captureText(&ctx.Reasoning, value)
	case "text_delta":
		value, _ := delta["text"].(string)
		ctx.captureText(&ctx.ResponseText, value)
	case "input_json_delta":
		if fragment, _ := delta["partial_json"].(string); fragment != "" {
			ctx.captureTool(int(index), "", "", fragment)
		}
	}
}

func (ctx *Context) cacheClaudeReasoning(requestCtx context.Context) error {
	if !ctx.canCaptureReasoning() || ctx.Reasoning.Len() == 0 {
		return nil
	}
	indexes := make([]int, 0, len(ctx.ToolCalls))
	for index := range ctx.ToolCalls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	content := make([]types.ClaudeContent, 0, len(indexes)+2)
	content = append(content, types.ClaudeContent{Type: "thinking", Thinking: ctx.Reasoning.String()})
	if ctx.ResponseText.Len() > 0 {
		content = append(content, types.ClaudeContent{Type: "text", Text: ctx.ResponseText.String()})
	}
	for _, index := range indexes {
		call := ctx.ToolCalls[index]
		var input any = map[string]any{}
		if call.Arguments.Len() > 0 {
			if err := json.Unmarshal([]byte(call.Arguments.String()), &input); err != nil {
				return err
			}
		}
		content = append(content, types.ClaudeContent{
			Type:  "tool_use",
			ID:    call.ID,
			Name:  call.Name,
			Input: input,
		})
	}
	return providers.CacheClaudeResponseReasoning(requestCtx, ctx.ReasoningCache, &types.ClaudeResponse{Role: "assistant", Content: content}, ctx.ReasoningScope)
}
