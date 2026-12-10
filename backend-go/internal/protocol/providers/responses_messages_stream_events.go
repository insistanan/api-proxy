// Responses → Messages 流事件构造：文本、思考、工具调用与用量收尾。
package providers

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

func (s *responsesToClaudeStreamState) captureUpstreamResponseID(root gjson.Result) {
	if s.upstreamResponseID != "" {
		return
	}
	if responseID := root.Get("response.id").String(); responseID != "" {
		s.upstreamResponseID = responseID
		return
	}
	// response.created 等事件可能把 id 放在顶层
	if eventType := root.Get("type").String(); strings.HasPrefix(eventType, "response.") {
		if responseID := root.Get("id").String(); responseID != "" && strings.HasPrefix(responseID, "resp_") {
			s.upstreamResponseID = responseID
		}
	}
}

func (s *responsesToClaudeStreamState) ensureMessageStart(root gjson.Result) []string {
	if s.messageStarted {
		return nil
	}
	if model := root.Get("response.model").String(); model != "" {
		s.model = model
	} else if model := root.Get("model").String(); model != "" {
		s.model = model
	}
	s.messageStarted = true
	// Prefer any early usage if present; otherwise leave zeros (stream handler may estimate).
	// captureResponsesUsage 已把 s.inputTokens 收敛成 uncached 余量，这里直接用。
	startInputTokens := s.inputTokens
	// cache_* 同时供管理端采集与 Claude 客户端计算完整上下文占用，客户端出口保持原样。
	startUsage := map[string]interface{}{
		"input_tokens":  startInputTokens,
		"output_tokens": 0,
	}
	if s.cacheReadInputTokens > 0 {
		startUsage["cache_read_input_tokens"] = s.cacheReadInputTokens
		startUsage["input_tokens_details"] = map[string]interface{}{
			"cached_tokens": s.cacheReadInputTokens,
		}
	}
	if s.cacheCreationInputTokens > 0 {
		startUsage["cache_creation_input_tokens"] = s.cacheCreationInputTokens
	}
	return []string{sse.ClaudeStart(s.responseID, s.model, startUsage)}
}

func (s *responsesToClaudeStreamState) emitTextDelta(text string) []string {
	if text == "" {
		return nil
	}
	s.assistantText.WriteString(text)
	out := s.closeReasoningBlock()
	out = s.blocks.text.start(out, &s.blocks, sse.ClaudeTextStart)
	return append(out, sse.ClaudeText(s.blocks.text.index, text))
}

func (s *responsesToClaudeStreamState) emitToolUse(root, item gjson.Result, key string, call *contract.ToolCallBuffer) []string {
	if status := item.Get("status").String(); (status != "" && status != "completed") || s.emittedToolCalls[key] {
		return nil
	}
	out := s.closeReasoningBlock()
	out = append(out, s.closeTextBlock()...)
	if call.CallID == "" {
		call.CallID = fmt.Sprintf("call_%d", s.blocks.next)
	}
	call.SetArguments(root.Get("arguments").String())
	input, err := contract.Arguments(call.Arguments.String(), call.CallID)
	if err != nil {
		s.failed, s.failedMessage = true, err.Error()
		return nil
	}
	s.stopReason = "tool_use"
	if key != "" {
		s.emittedToolCalls[key] = true
	}
	return append(out, processToolUsePart(call.CallID, call.Name, input, s.blocks.takeIndex())...)
}

func (s *responsesToClaudeStreamState) toolCall(key string) *contract.ToolCallBuffer {
	call := s.toolCalls[key]
	if call == nil {
		call = &contract.ToolCallBuffer{}
		if key != "" {
			s.toolCalls[key] = call
			s.toolCallOrder = append(s.toolCallOrder, key)
		}
	}
	return call
}

func (s *responsesToClaudeStreamState) captureToolCall(root, item gjson.Result, key string) *contract.ToolCallBuffer {
	call := s.toolCall(key)
	id, name := item.Get("call_id").String(), item.Get("name").String()
	if id == "" {
		id = root.Get("call_id").String()
	}
	if name == "" {
		name = root.Get("name").String()
	}
	call.SetIdentity(id, name)
	arguments := item.Get("arguments").String()
	if arguments == "" {
		arguments = root.Get("arguments").String()
	}
	if arguments == "" {
		if input := item.Get("input"); input.Exists() {
			arguments = input.Raw
			if input.Type == gjson.String {
				arguments = string(codec.MustMarshal(map[string]string{"input": input.String()}))
			}
		}
	}
	call.SetArguments(arguments)
	return call
}

func (s *responsesToClaudeStreamState) outputFingerprint() (string, error) {
	if s == nil || !s.completed {
		return "", nil
	}
	if len(s.completedOutput) > 0 {
		return responsesAssistantOutputFingerprint(s.completedOutput)
	}
	items := make([]types.ResponsesItem, 0, len(s.toolCallOrder)+1)
	if s.assistantText.Len() > 0 {
		items = append(items, types.ResponsesItem{
			Type: "message", Role: "assistant",
			Content: []interface{}{map[string]interface{}{
				"type": "output_text", "text": s.assistantText.String(),
			}},
		})
	}
	for _, key := range s.toolCallOrder {
		call := s.toolCalls[key]
		if call == nil {
			continue
		}
		items = append(items, types.ResponsesItem{
			Type: "function_call", CallID: call.CallID, Name: call.Name, Arguments: call.Arguments.String(),
		})
	}
	return responsesAssistantOutputFingerprint(items)
}

func responsesToolCallKey(root, item gjson.Result) string {
	if itemID := item.Get("id").String(); itemID != "" {
		return itemID
	}
	if itemID := root.Get("item_id").String(); itemID != "" {
		return itemID
	}
	if outputIndex := root.Get("output_index"); outputIndex.Exists() {
		return fmt.Sprintf("output_%d", outputIndex.Int())
	}
	if callID := item.Get("call_id").String(); callID != "" {
		return callID
	}
	if callID := root.Get("call_id").String(); callID != "" {
		return callID
	}
	return ""
}

func (s *responsesToClaudeStreamState) closeTextBlock() []string {
	return s.blocks.text.stop(nil)
}

func (s *responsesToClaudeStreamState) emitReasoningDelta(text string) []string {
	if text == "" {
		return nil
	}
	out := s.blocks.reasoning.start(nil, &s.blocks, sse.ClaudeThinkingStart)
	return append(out, sse.ClaudeThinking(s.blocks.reasoning.index, text))
}

func (s *responsesToClaudeStreamState) closeReasoningBlock() []string {
	return s.blocks.reasoning.stop(nil)
}

func responsesStreamOutputItem(item gjson.Result) (types.ResponsesItem, bool) {
	if !item.Exists() || !item.IsObject() {
		return types.ResponsesItem{}, false
	}
	payload, err := json.Marshal(item.Value())
	if err != nil {
		return types.ResponsesItem{}, false
	}
	var parsed types.ResponsesItem
	if err := json.Unmarshal(payload, &parsed); err != nil || parsed.Type == "" {
		return types.ResponsesItem{}, false
	}
	if parsed.Content == nil {
		if parsed.Type == "custom_tool_call" {
			parsed.Content = item.Get("input").Value()
		} else {
			parsed.Content = item.Get("output").Value()
		}
	}
	return parsed, true
}

func (s *responsesToClaudeStreamState) emitMessageDelta() []string {
	if s.stopReason == "" {
		s.stopReason = "end_turn"
	}
	return []string{claudeDeltaWithOpenAIUsage(s.stopReason, types.Usage{
		InputTokens: s.inputTokens, OutputTokens: s.outputTokens,
		CacheReadInputTokens: s.cacheReadInputTokens, CacheCreationInputTokens: s.cacheCreationInputTokens,
	}, true)}
}

// captureResponsesUsage extracts usage/cache fields from Responses SSE payloads.
// OpenAI Responses commonly places usage under response.usage on response.completed:
//
//	input_tokens, output_tokens, input_tokens_details.cached_tokens
//
// Some gateways also emit top-level usage or cache_read_input_tokens.
func (s *responsesToClaudeStreamState) captureResponsesUsage(root gjson.Result) {
	usageNode := root.Get("response.usage")
	if !usageNode.Exists() {
		usageNode = root.Get("usage")
	}
	if !usageNode.Exists() {
		return
	}

	// reportedInput 保留"本次上游报出的原始 input"，减法绑定它而不是 s.inputTokens：
	// 一条流里 captureResponsesUsage 会被多次调用，绑定累积字段会重复相减。
	reportedInput := 0
	if v := usageNode.Get("input_tokens"); v.Exists() && v.Int() > 0 {
		reportedInput = int(v.Int())
	} else if v := usageNode.Get("prompt_tokens"); v.Exists() && v.Int() > 0 {
		reportedInput = int(v.Int())
	}
	if reportedInput > 0 {
		s.inputTokens = reportedInput
	}
	if v := usageNode.Get("output_tokens"); v.Exists() && v.Int() > 0 {
		s.outputTokens = int(v.Int())
	} else if v := usageNode.Get("completion_tokens"); v.Exists() && v.Int() > 0 {
		s.outputTokens = int(v.Int())
	}

	// 缓存量按字段名分开保存 provenance：折叠成一个值就判不出 input_tokens 是否已含缓存。
	//   cacheReadAnthropic —— cache_read_input_tokens，上游本就按 uncached 报 input。
	//   cacheReadSubset    —— *_tokens_details.cached_tokens，OpenAI 语义 cached ⊆ input。
	cacheReadAnthropic := int64(0)
	cacheReadSubset := int64(0)
	if v := usageNode.Get("cache_read_input_tokens"); v.Exists() && v.Int() > 0 {
		cacheReadAnthropic = v.Int()
	}
	if v := usageNode.Get("input_tokens_details.cached_tokens"); v.Exists() && v.Int() > 0 {
		cacheReadSubset = v.Int()
	} else if v := usageNode.Get("prompt_tokens_details.cached_tokens"); v.Exists() && v.Int() > 0 {
		cacheReadSubset = v.Int()
	}
	cacheRead := cacheReadAnthropic
	if cacheRead == 0 {
		cacheRead = cacheReadSubset
	}
	if cacheRead > 0 {
		s.cacheReadInputTokens = int(cacheRead)
	}

	if v := usageNode.Get("cache_creation_input_tokens"); v.Exists() && v.Int() > 0 {
		s.cacheCreationInputTokens = int(v.Int())
	}

	// input_tokens 收敛到 Anthropic uncached 口径，判据与 normalizeOpenAIUsage 完全一致：
	// 只有当缓存量来自 subset 式字段名、且上游没给 Anthropic 式 cache_read_input_tokens 时，
	// input_tokens 才是含缓存的总量，必须减；上游给了 Anthropic 名就说明它已经拆好了，
	// 再减一次是双减。客户端按契约求和 input_tokens + cache_read 才回到真实占用。
	if reportedInput > 0 && cacheReadSubset > 0 && cacheReadAnthropic == 0 {
		s.inputTokens = reportedInput - int(cacheReadSubset)
		if s.inputTokens < 0 {
			// 上游异常回包（cached > input）。钳制到 0，不让负数流进客户端与指标。
			s.inputTokens = 0
		}
		// 扣减前的原始 input 就是上游报告的输入总量，单独保留给日志、指标与账本。
		s.inputTotalTokens = reportedInput
	}
}
