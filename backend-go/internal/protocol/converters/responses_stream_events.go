package converters

import (
	"fmt"
	"sort"
	"time"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

func (s *responsesStreamState) nextSeq() int {
	s.Seq++
	return s.Seq
}

func (s *responsesStreamState) start(id string, originalRequestJSON []byte) []sse.Event {
	if s.Started {
		return nil
	}
	s.Started = true
	s.ResponseID = id
	s.CreatedAt = time.Now().Unix()
	return []sse.Event{
		{Name: "response.created", Payload: sse.ResponsesLifecycle{Type: "response.created", SequenceNumber: s.nextSeq(), Response: s.responseEnvelope("in_progress", originalRequestJSON)}},
		{Name: "response.in_progress", Payload: sse.ResponsesLifecycle{Type: "response.in_progress", SequenceNumber: s.nextSeq(), Response: s.responseEnvelope("in_progress", originalRequestJSON)}},
	}
}

func (s *responsesStreamState) ensureStarted(originalRequestJSON []byte) []sse.Event {
	if s.Started {
		return nil
	}
	return s.start(fmt.Sprintf("resp_%d", time.Now().UnixNano()), originalRequestJSON)
}

func (s *responsesStreamState) responseEnvelope(status string, originalRequestJSON []byte) map[string]interface{} {
	resp := map[string]interface{}{"id": s.ResponseID, "object": "response", "created_at": s.CreatedAt, "status": status}
	if originalRequestJSON != nil {
		root := gjson.ParseBytes(originalRequestJSON)
		for _, key := range []string{"model", "instructions", "max_output_tokens", "parallel_tool_calls", "previous_response_id", "reasoning", "tool_choice", "tools", "top_p", "temperature", "metadata"} {
			if v := root.Get(key); v.Exists() {
				resp[key] = v.Value()
			}
		}
	}
	return resp
}

func (s *responsesStreamState) startClaudeBlock(index int, block gjson.Result) []sse.Event {
	blockType := block.Get("type").String()
	switch blockType {
	case "text":
		out := s.startTextBlock(index)
		return append(out, s.emitIndexedTextDelta(index, block.Get("text").String())...)
	case "thinking":
		out := s.startReasoningBlock(index)
		s.captureReasoningSignature(index, block.Get("signature").String())
		return append(out, s.emitIndexedReasoningDelta(index, block.Get("thinking").String())...)
	case "tool_use":
		callID := block.Get("id").String()
		name := block.Get("name").String()
		out := s.startFunctionBlock(index, callID, name)
		s.Blocks[index].InitialArgs = block.Get("input").Raw
		return out
	default:
		return nil
	}
}

func (s *responsesStreamState) deltaClaudeBlock(index int, delta gjson.Result) []sse.Event {
	deltaType := delta.Get("type").String()
	switch deltaType {
	case "text_delta":
		return s.emitIndexedTextDelta(index, delta.Get("text").String())
	case "thinking_delta":
		return s.emitIndexedReasoningDelta(index, delta.Get("thinking").String())
	case "signature_delta":
		return s.captureReasoningSignature(index, delta.Get("signature").String())
	case "input_json_delta":
		return s.emitIndexedFunctionArgsDelta(index, delta.Get("partial_json").String())
	default:
		return nil
	}
}

func (s *responsesStreamState) startTextBlock(index int) []sse.Event {
	itemID := fmt.Sprintf("msg_%s_%d", s.ResponseID, index)
	s.Blocks[index] = &responsesStreamBlock{ItemID: itemID, Type: "text"}
	item := map[string]interface{}{"id": itemID, "type": "message", "status": "in_progress", "role": "assistant", "content": []interface{}{}}
	return []sse.Event{{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
		Type: "response.output_item.added", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
	}}}
}

func (s *responsesStreamState) startReasoningBlock(index int) []sse.Event {
	itemID := fmt.Sprintf("rs_%s_%d", s.ResponseID, index)
	s.Blocks[index] = &responsesStreamBlock{ItemID: itemID, Type: "reasoning"}
	item := map[string]interface{}{"id": itemID, "type": "reasoning", "status": "in_progress", "summary": []interface{}{}}
	return []sse.Event{{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
		Type: "response.output_item.added", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
	}}}
}

func (s *responsesStreamState) startFunctionBlock(index int, callID string, name string) []sse.Event {
	if callID == "" {
		callID = fmt.Sprintf("call_%d", index)
	}
	itemID := fmt.Sprintf("fc_%s", callID)
	s.Blocks[index] = &responsesStreamBlock{ItemID: itemID, Type: "function_call", Name: name, CallID: callID}
	item := buildChatToolCallOutputItem(callID, name, "{}", s.Tools)
	item["id"], item["status"] = itemID, "in_progress"
	if item["type"] == "custom_tool_call" {
		item["input"] = ""
	} else {
		item["arguments"] = ""
	}
	return []sse.Event{{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
		Type: "response.output_item.added", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
	}}}
}

// Gemini 没有 block index；按实际到达顺序分配连续的输出条目。
func (s *responsesStreamState) geminiBlock(kind string) (int, []sse.Event) {
	if s.ActiveGeminiKind == kind {
		return s.ActiveGeminiIndex, nil
	}
	var out []sse.Event
	if s.ActiveGeminiKind != "" {
		out = s.stopBlock(s.ActiveGeminiIndex)
	}
	index := s.NextOutputIndex
	s.NextOutputIndex++
	s.ActiveGeminiKind, s.ActiveGeminiIndex = kind, index
	return index, out
}
func (s *responsesStreamState) emitTextDelta(text string) []sse.Event {
	index, out := s.geminiBlock("text")
	return append(out, s.emitIndexedTextDelta(index, text)...)
}
func (s *responsesStreamState) emitReasoningDelta(text string) []sse.Event {
	index, out := s.geminiBlock("reasoning")
	return append(out, s.emitIndexedReasoningDelta(index, text)...)
}

func (s *responsesStreamState) emitIndexedTextDelta(index int, text string) []sse.Event {
	if text == "" {
		return nil
	}
	if _, ok := s.Blocks[index]; !ok {
		out := s.startTextBlock(index)
		out = append(out, s.emitIndexedTextDelta(index, text)...)
		return out
	}
	block := s.Blocks[index]
	block.Text.WriteString(text)
	return []sse.Event{{Name: "response.output_text.delta", Payload: sse.ResponsesTextDelta{
		Type: "response.output_text.delta", SequenceNumber: s.nextSeq(), ItemID: block.ItemID,
		OutputIndex: index, ContentIndex: 0, Delta: text,
	}}}
}

func (s *responsesStreamState) emitIndexedReasoningDelta(index int, text string) []sse.Event {
	if text == "" {
		return nil
	}
	if _, ok := s.Blocks[index]; !ok {
		out := s.startReasoningBlock(index)
		out = append(out, s.emitIndexedReasoningDelta(index, text)...)
		return out
	}
	block := s.Blocks[index]
	block.Text.WriteString(text)
	return []sse.Event{{Name: "response.reasoning_summary_text.delta", Payload: sse.ResponsesReasoningTextDelta{
		Type: "response.reasoning_summary_text.delta", SequenceNumber: s.nextSeq(), ItemID: block.ItemID,
		OutputIndex: index, SummaryIndex: 0, Delta: text,
	}}}
}

func (s *responsesStreamState) captureReasoningSignature(index int, signature string) []sse.Event {
	if signature == "" {
		return nil
	}
	var out []sse.Event
	if _, ok := s.Blocks[index]; !ok {
		out = append(out, s.startReasoningBlock(index)...)
	}
	if block := s.Blocks[index]; block != nil {
		block.Signature = signature
	}
	return out
}

func (s *responsesStreamState) emitFunctionCall(callID, name, args string) []sse.Event {
	var out []sse.Event
	if s.ActiveGeminiKind != "" {
		out = s.stopBlock(s.ActiveGeminiIndex)
		s.ActiveGeminiKind = ""
	}
	index := s.NextOutputIndex
	s.NextOutputIndex++
	if callID == "" {
		callID = fmt.Sprintf("call_%d", index)
	}
	out = append(out, s.startFunctionBlock(index, callID, name)...)
	return append(out, s.emitIndexedFunctionArgsDelta(index, args)...)
}

func (s *responsesStreamState) emitIndexedFunctionArgsDelta(index int, delta string) []sse.Event {
	if delta == "" {
		return nil
	}
	block := s.Blocks[index]
	if block == nil {
		return nil
	}
	block.Args.WriteString(delta)
	if spec, ok := s.Tools[block.Name]; ok && spec.Kind != responseToolKindFunction {
		return nil
	}
	return []sse.Event{{Name: "response.function_call_arguments.delta", Payload: sse.ResponsesFunctionCallArgsDelta{
		Type: "response.function_call_arguments.delta", SequenceNumber: s.nextSeq(), ItemID: block.ItemID,
		OutputIndex: index, Delta: delta,
	}}}
}

func (s *responsesStreamState) stopBlock(index int) []sse.Event {
	block, ok := s.Blocks[index]
	if !ok {
		return nil
	}
	delete(s.Blocks, index)
	switch block.Type {
	case "text":
		return s.stopTextBlock(index, block)
	case "reasoning":
		return s.stopReasoningBlock(index, block)
	case "function_call":
		return s.stopFunctionBlock(index, block)
	}
	return nil
}

func (s *responsesStreamState) stopTextBlock(index int, block *responsesStreamBlock) []sse.Event {
	item := map[string]interface{}{"id": block.ItemID, "type": "message", "status": s.Completion.Status, "role": "assistant", "content": []interface{}{map[string]interface{}{"type": "output_text", "text": block.Text.String()}}}
	s.Output[index] = item
	return []sse.Event{
		{Name: "response.output_text.done", Payload: sse.ResponsesTextDone{
			Type: "response.output_text.done", SequenceNumber: s.nextSeq(), ItemID: block.ItemID,
			OutputIndex: index, ContentIndex: 0, Text: block.Text.String(),
		}},
		{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
			Type: "response.output_item.done", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
		}},
	}
}

func (s *responsesStreamState) stopReasoningBlock(index int, block *responsesStreamBlock) []sse.Event {
	text := block.Text.String()
	item := map[string]interface{}{"id": block.ItemID, "type": "reasoning", "status": s.Completion.Status, "summary": []interface{}{map[string]interface{}{"type": "summary_text", "text": text}}}
	if block.Signature != "" {
		item["encrypted_content"] = block.Signature
	}
	s.Output[index] = item
	return []sse.Event{
		{Name: "response.reasoning_summary_text.done", Payload: sse.ResponsesReasoningTextDone{
			Type: "response.reasoning_summary_text.done", SequenceNumber: s.nextSeq(), ItemID: block.ItemID,
			OutputIndex: index, SummaryIndex: 0, Text: text,
		}},
		{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
			Type: "response.output_item.done", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
		}},
	}
}

// stopFunctionBlock 定稿工具调用块；参数还原或工具项恢复失败时写入 s.Err 并返回 nil。
func (s *responsesStreamState) stopFunctionBlock(index int, block *responsesStreamBlock) []sse.Event {
	args, err := contract.StreamArguments(block.InitialArgs, block.Args.String(), block.CallID)
	if err != nil {
		s.Err = err
		return nil
	}
	item, err := restoreResponseToolItem(types.ResponsesItem{ID: block.ItemID, Type: "function_call", Status: s.Completion.Status, CallID: block.CallID, Name: block.Name, Arguments: args}, s.Tools)
	if err != nil {
		s.Err = err
		return nil
	}
	s.Output[index] = item
	var out []sse.Event
	switch item.Type {
	case "custom_tool_call":
		// custom_tool_call_input.done：自定义工具的参数终止事件，input 携带
		// 还原后的自由文本，与 function_call_arguments.done 互斥。
		out = append(out, sse.Event{Name: "response.custom_tool_call_input.delta", Payload: sse.ResponsesCustomToolCallInputDelta{
			Type: "response.custom_tool_call_input.delta", SequenceNumber: s.nextSeq(), ItemID: item.ID,
			OutputIndex: index, Delta: item.Content,
		}})
		out = append(out, sse.Event{Name: "response.custom_tool_call_input.done", Payload: sse.ResponsesCustomToolCallInputDone{
			Type: "response.custom_tool_call_input.done", SequenceNumber: s.nextSeq(), ItemID: item.ID,
			OutputIndex: index, Input: item.Content,
		}})
	case "tool_search_call":
		// tool_search_call 没有参数终止事件，只发 item 定稿。
	default:
		out = append(out, sse.Event{Name: "response.function_call_arguments.done", Payload: sse.ResponsesFunctionCallArgsDone{
			Type: "response.function_call_arguments.done", SequenceNumber: s.nextSeq(), ItemID: item.ID,
			OutputIndex: index, Arguments: args,
		}})
	}
	return append(out, sse.Event{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
		Type: "response.output_item.done", SequenceNumber: s.nextSeq(), OutputIndex: index, Item: item,
	}})
}

func (s *responsesStreamState) closeAllBlocks() []sse.Event {
	var out []sse.Event
	indexes := make([]int, 0, len(s.Blocks))
	for idx := range s.Blocks {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	for _, idx := range indexes {
		out = append(out, s.stopBlock(idx)...)
	}
	return out
}

func (s *responsesStreamState) completed(originalRequestJSON []byte) []sse.Event {
	if s.Completed || s.Err != nil {
		return nil
	}
	s.Completed = true
	resp := s.responseEnvelope(s.Completion.Status, originalRequestJSON)
	s.Completion.Apply(resp)
	indices := make([]int, 0, len(s.Output))
	for index := range s.Output {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	output := make([]interface{}, 0, len(indices))
	for _, index := range indices {
		output = append(output, s.Output[index])
	}
	resp["output"], resp["usage"] = output, s.Usage
	event := "response." + s.Completion.Status
	return []sse.Event{{Name: event, Payload: sse.ResponsesLifecycle{
		Type: event, SequenceNumber: s.nextSeq(), Response: resp,
	}}}
}

func (s *responsesStreamState) captureUsage(usage gjson.Result) {
	if v := usage.Get("input_tokens"); v.Exists() {
		s.Usage.InputTokens = int(v.Int())
	}
	if v := usage.Get("output_tokens"); v.Exists() {
		s.Usage.OutputTokens = int(v.Int())
	}
	if v := usage.Get("output_tokens_details.thinking_tokens"); v.Exists() && v.Int() > 0 {
		// 上游 Claude 的思考明细字段名是 thinking_tokens，Responses 出口统一为 reasoning_tokens。
		s.Usage.OutputTokensDetails = &types.OutputTokensDetails{ReasoningTokens: int(v.Int())}
	}
	if v := usage.Get("cache_creation_input_tokens"); v.Exists() {
		s.Usage.CacheCreationInputTokens = int(v.Int())
	}
	if v := usage.Get("cache_creation_5m_input_tokens"); v.Exists() {
		s.Usage.CacheCreation5mInputTokens = int(v.Int())
	}
	if v := usage.Get("cache_creation_1h_input_tokens"); v.Exists() {
		s.Usage.CacheCreation1hInputTokens = int(v.Int())
	}
	if v := usage.Get("cache_read_input_tokens"); v.Exists() {
		s.Usage.CacheReadInputTokens = int(v.Int())
	}
	if v := usage.Get("input_tokens_details.cached_tokens"); v.Exists() && v.Int() > 0 {
		cachedTokens := int(v.Int())
		if s.Usage.CacheReadInputTokens == 0 {
			s.Usage.CacheReadInputTokens = cachedTokens
		}
		// 流式累积快照可能合法地出现 cached >= input（跨请求累积），此时保留原值
		// 不做钳制归零；只在确定可减时走 tokenusage 的 subset 扣减。
		if s.Usage.InputTokens > cachedTokens && usage.Get("cache_read_input_tokens").Exists() == false {
			s.Usage.InputTokens = tokenusage.UncachedInputTokens(s.Usage.InputTokens, cachedTokens)
		}
	}
	if v := usage.Get("prompt_tokens_details.cached_tokens"); v.Exists() && v.Int() > 0 && s.Usage.CacheReadInputTokens == 0 {
		cachedTokens := int(v.Int())
		s.Usage.CacheReadInputTokens = cachedTokens
		if s.Usage.InputTokens > cachedTokens {
			s.Usage.InputTokens = tokenusage.UncachedInputTokens(s.Usage.InputTokens, cachedTokens)
		}
	}
	s.Usage.CacheTTL = tokenusage.ClaudeCacheTTL(s.Usage.CacheCreation5mInputTokens, s.Usage.CacheCreation1hInputTokens)
	if s.Usage.CacheReadInputTokens > 0 {
		s.Usage.InputTokensDetails = &types.InputTokensDetails{CachedTokens: s.Usage.CacheReadInputTokens}
	}
	s.Usage.TotalTokens = s.Usage.InputTokens + s.Usage.OutputTokens
}
