// Chat → Responses 流事件收尾：内容块关闭与 completed 事件构造。
package converters

import (
	"fmt"
	"sort"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

// closeReasoningBlock 关闭 reasoning block
func (st *chatToResponsesState) closeReasoningBlock() []sse.Event {
	if !st.ReasoningActive {
		return nil
	}

	var out []sse.Event
	full := st.ReasoningBuf.String()

	// response.reasoning_summary_text.done
	out = append(out, sse.Event{Name: "response.reasoning_summary_text.done", Payload: sse.ResponsesReasoningTextDone{
		Type: "response.reasoning_summary_text.done", SequenceNumber: st.seqNext(), ItemID: st.ReasoningItemID,
		OutputIndex: st.ReasoningIndex, SummaryIndex: 0, Text: full,
	}})

	// response.reasoning_summary_part.done
	out = append(out, sse.Event{Name: "response.reasoning_summary_part.done", Payload: sse.ResponsesReasoningPartDone{
		Type: "response.reasoning_summary_part.done", SequenceNumber: st.seqNext(), ItemID: st.ReasoningItemID,
		OutputIndex: st.ReasoningIndex, SummaryIndex: 0, Part: sse.SummaryPart{Type: "summary_text", Text: full},
	}})

	// response.output_item.done for reasoning
	// 保存原始推理与展示摘要的区别，客户端或本地会话重放时只回传 reasoning_text。
	item := map[string]interface{}{
		"id": st.ReasoningItemID, "type": "reasoning", "status": "completed",
		"summary": []interface{}{map[string]interface{}{"type": "summary_text", "text": full}},
		"content": []interface{}{map[string]interface{}{"type": "reasoning_text", "text": full}},
	}
	out = append(out, sse.Event{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
		Type: "response.output_item.done", SequenceNumber: st.seqNext(), OutputIndex: st.ReasoningIndex, Item: item,
	}})

	st.ReasoningActive = false
	return out
}

// closeTextBlock 关闭 text block
func (st *chatToResponsesState) closeTextBlock() []sse.Event {
	if !st.InTextBlock {
		return nil
	}

	var out []sse.Event
	outputIndex := 0
	if st.ReasoningPartAdded {
		outputIndex = 1
	}

	// response.output_text.done
	out = append(out, sse.Event{Name: "response.output_text.done", Payload: sse.ResponsesTextDone{
		Type: "response.output_text.done", SequenceNumber: st.seqNext(), ItemID: st.CurrentMsgID,
		OutputIndex: outputIndex, ContentIndex: 0, Text: st.TextBuf.String(), Logprobs: []interface{}{},
	}})

	// response.content_part.done
	out = append(out, sse.Event{Name: "response.content_part.done", Payload: sse.ResponsesContentPartDone{
		Type: "response.content_part.done", SequenceNumber: st.seqNext(), ItemID: st.CurrentMsgID,
		OutputIndex: outputIndex, ContentIndex: 0,
		Part: sse.OutputTextPart{Type: "output_text", Annotations: []interface{}{}, Logprobs: []interface{}{}, Text: st.TextBuf.String()},
	}})

	// response.output_item.done for message
	item := map[string]interface{}{
		"id": st.CurrentMsgID, "type": "message", "status": st.Completion.Status,
		"content": []interface{}{map[string]interface{}{
			"type": "output_text", "annotations": []interface{}{}, "logprobs": []interface{}{}, "text": st.TextBuf.String(),
		}},
		"role": "assistant",
	}
	out = append(out, sse.Event{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
		Type: "response.output_item.done", SequenceNumber: st.seqNext(), OutputIndex: outputIndex, Item: item,
	}})

	st.InTextBlock = false
	return out
}

// closeFuncBlocks 关闭所有 function call blocks
func (st *chatToResponsesState) closeFuncBlocks() []sse.Event {
	if !st.InFuncBlock || len(st.FuncArgsBuf) == 0 {
		return nil
	}

	var out []sse.Event

	// 收集并排序索引
	idxs := make([]int, 0, len(st.FuncArgsBuf))
	for idx := range st.FuncArgsBuf {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)

	for _, idx := range idxs {
		args := ""
		if buf := st.FuncArgsBuf[idx]; buf != nil && buf.Len() > 0 {
			args = buf.String()
		}
		callID := st.FuncCallIDs[idx]
		name := st.FuncNames[idx]
		if !st.ToolAdded[idx] {
			st.Err = fmt.Errorf("Chat 工具 index=%d 结束时缺少调用 ID 或名称", idx)
			return nil
		}
		if _, err := restoreResponseToolItem(types.ResponsesItem{Type: "function_call", Name: name, CallID: callID, Arguments: args}, st.CustomTools); err != nil {
			st.Err = err
			return nil
		}
		itemID, itemType, itemName, namespace, execution, argumentValue := classifyChatToolCall(name, callID, args, st.CustomTools)

		// 计算 output_index
		outputIndex := idx
		if st.ReasoningPartAdded {
			outputIndex += 1
		}
		if st.CurrentMsgID != "" {
			outputIndex += 1
		}

		if ev, ok := st.funcDoneEvent(itemType, itemID, itemName, outputIndex, args, argumentValue); ok {
			out = append(out, ev)
		}
		item := buildFuncOutputItem(itemID, itemType, itemName, namespace, execution, argumentValue, callID, st.Completion.Status)
		out = append(out, sse.Event{Name: "response.output_item.done", Payload: sse.ResponsesOutputItemDone{
			Type: "response.output_item.done", SequenceNumber: st.seqNext(), OutputIndex: outputIndex, Item: item,
		}})
	}

	st.InFuncBlock = false
	return out
}

// funcDoneEvent 生成工具调用的参数终止事件：custom_tool_call 发 custom_tool_call_input.done（input 为还原后的自由文本），
// function_call（含 tool_search 沿用）发 function_call_arguments.done；其他类型不发。
func (st *chatToResponsesState) funcDoneEvent(itemType, itemID, itemName string, outputIndex int, args string, argumentValue interface{}) (sse.Event, bool) {
	switch itemType {
	case "custom_tool_call":
		return sse.Event{Name: "response.custom_tool_call_input.done", Payload: sse.ResponsesCustomToolCallInputDone{
			Type: "response.custom_tool_call_input.done", SequenceNumber: st.seqNext(), ItemID: itemID,
			OutputIndex: outputIndex, Input: argumentValue,
		}}, true
	case "function_call":
		doneName := itemName
		if doneName == "" {
			doneName = openAIChatToolSearchName
		}
		return sse.Event{Name: "response.function_call_arguments.done", Payload: sse.ResponsesFunctionCallArgsDone{
			Type: "response.function_call_arguments.done", SequenceNumber: st.seqNext(), ItemID: itemID,
			Name: doneName, OutputIndex: outputIndex, Arguments: args,
		}}, true
	}
	return sse.Event{}, false
}

// buildFuncOutputItem 组装工具调用 output_item.done 的 item。
func buildFuncOutputItem(itemID, itemType, itemName, namespace string, execution, argumentValue interface{}, callID, status string) map[string]interface{} {
	item := map[string]interface{}{
		"id": itemID, "type": itemType, "status": status,
		"arguments": "", "call_id": callID,
	}
	switch itemType {
	case "custom_tool_call":
		item["name"] = itemName
		delete(item, "arguments")
		item["input"] = argumentValue
	case "tool_search_call":
		delete(item, "name")
		item["execution"] = execution
		item["arguments"] = argumentValue
	default:
		item["name"] = itemName
		item["arguments"] = argumentValue
		if namespace != "" {
			item["namespace"] = namespace
		}
	}
	return item
}

// generateCompletedEvents 生成完成事件
func (st *chatToResponsesState) generateCompletedEvents(originalRequestRawJSON []byte) []sse.Event {
	if st.Completed || st.Failed || st.Err != nil || st.FirstChunk {
		return nil
	}
	st.Completed = true
	var out []sse.Event

	// 先关闭所有打开的 blocks
	if st.ReasoningActive {
		out = append(out, st.closeReasoningBlock()...)
	}
	if st.InTextBlock {
		out = append(out, st.closeTextBlock()...)
	}
	if st.InFuncBlock {
		out = append(out, st.closeFuncBlocks()...)
	}

	if st.Err != nil {
		return nil
	}

	resp := map[string]interface{}{
		"id": st.ResponseID, "object": "response", "created_at": st.CreatedAt,
		"status": st.Completion.Status, "background": false, "error": nil,
	}
	if st.Completion.Reason != "" {
		resp["incomplete_details"] = map[string]interface{}{"reason": st.Completion.Reason}
	}

	injectCompletedRequestFields(resp, originalRequestRawJSON)
	if outputs := st.buildCompletedOutputs(); len(outputs) > 0 {
		resp["output"] = outputs
	}
	resp["usage"] = st.buildCompletedUsage()

	event := "response." + st.Completion.Status
	out = append(out, sse.Event{Name: event, Payload: sse.ResponsesLifecycle{
		Type: event, SequenceNumber: st.seqNext(), Response: resp,
	}})
	return out
}

// injectCompletedRequestFields 把原始请求中的回显字段写入完成事件的 response。
func injectCompletedRequestFields(resp map[string]interface{}, originalRequestRawJSON []byte) {
	if originalRequestRawJSON == nil {
		return
	}
	req := gjson.ParseBytes(originalRequestRawJSON)
	if v := req.Get("instructions"); v.Exists() {
		resp["instructions"] = v.String()
	}
	if v := req.Get("max_output_tokens"); v.Exists() {
		resp["max_output_tokens"] = v.Int()
	}
	if v := req.Get("model"); v.Exists() {
		resp["model"] = v.String()
	}
	if v := req.Get("parallel_tool_calls"); v.Exists() {
		resp["parallel_tool_calls"] = v.Bool()
	}
	if v := req.Get("previous_response_id"); v.Exists() {
		resp["previous_response_id"] = v.String()
	}
	if v := req.Get("reasoning"); v.Exists() {
		resp["reasoning"] = v.Value()
	}
	if v := req.Get("temperature"); v.Exists() {
		resp["temperature"] = v.Float()
	}
	if v := req.Get("tool_choice"); v.Exists() {
		resp["tool_choice"] = v.Value()
	}
	if v := req.Get("tools"); v.Exists() {
		resp["tools"] = v.Value()
	}
	if v := req.Get("top_p"); v.Exists() {
		resp["top_p"] = v.Float()
	}
	if v := req.Get("metadata"); v.Exists() {
		resp["metadata"] = v.Value()
	}
}

// buildCompletedOutputs 按 reasoning、message、function_call（按索引升序）的顺序构建 output 数组。
func (st *chatToResponsesState) buildCompletedOutputs() []interface{} {
	var outputs []interface{}
	if st.ReasoningBuf.Len() > 0 || st.ReasoningPartAdded {
		outputs = append(outputs, map[string]interface{}{
			"id":     st.ReasoningItemID,
			"type":   "reasoning",
			"status": st.Completion.Status,
			"summary": []interface{}{map[string]interface{}{
				"type": "summary_text",
				"text": st.ReasoningBuf.String(),
			}},
			"content": []interface{}{map[string]interface{}{"type": "reasoning_text", "text": st.ReasoningBuf.String()}},
		})
	}
	if st.TextBuf.Len() > 0 || st.CurrentMsgID != "" {
		outputs = append(outputs, map[string]interface{}{
			"id":     st.CurrentMsgID,
			"type":   "message",
			"status": st.Completion.Status,
			"content": []interface{}{map[string]interface{}{
				"type":        "output_text",
				"annotations": []interface{}{},
				"logprobs":    []interface{}{},
				"text":        st.TextBuf.String(),
			}},
			"role": "assistant",
		})
	}
	if len(st.FuncArgsBuf) == 0 {
		return outputs
	}
	idxs := make([]int, 0, len(st.FuncArgsBuf))
	for idx := range st.FuncArgsBuf {
		idxs = append(idxs, idx)
	}
	for i := 0; i < len(idxs); i++ {
		for j := i + 1; j < len(idxs); j++ {
			if idxs[j] < idxs[i] {
				idxs[i], idxs[j] = idxs[j], idxs[i]
			}
		}
	}
	for _, idx := range idxs {
		args := ""
		if b := st.FuncArgsBuf[idx]; b != nil {
			args = b.String()
		}
		item := buildChatToolCallOutputItem(st.FuncCallIDs[idx], st.FuncNames[idx], args, st.CustomTools)
		item["status"] = st.Completion.Status
		outputs = append(outputs, item)
	}
	return outputs
}

// buildCompletedUsage 构建完成事件的 usage。基础字段始终输出（即使为 0），
// 以便 handler 的 patchResponsesCompletedEventUsage / injectResponsesUsageToCompletedEvent 检测并替换为本地估算值。
func (st *chatToResponsesState) buildCompletedUsage() map[string]interface{} {
	reasoningTokens := st.ReasoningTokens
	if reasoningTokens == 0 && st.ReasoningBuf.Len() > 0 {
		reasoningTokens = int64(st.ReasoningBuf.Len() / 4)
	}
	usage := map[string]interface{}{
		"input_tokens":  st.InputTokens,
		"output_tokens": st.OutputTokens,
		"total_tokens":  st.InputTokens + st.OutputTokens,
	}
	if st.CachedTokens > 0 {
		usage["input_tokens_details"] = map[string]interface{}{"cached_tokens": st.CachedTokens}
	}
	if reasoningTokens > 0 {
		usage["output_tokens_details"] = map[string]interface{}{"reasoning_tokens": reasoningTokens}
	}
	if st.CacheCreationTokens > 0 {
		usage["cache_creation_input_tokens"] = st.CacheCreationTokens
	}
	if st.CacheCreation5mTokens > 0 {
		usage["cache_creation_5m_input_tokens"] = st.CacheCreation5mTokens
	}
	if st.CacheCreation1hTokens > 0 {
		usage["cache_creation_1h_input_tokens"] = st.CacheCreation1hTokens
	}
	if st.CachedTokens > 0 {
		usage["cache_read_input_tokens"] = st.CachedTokens
	}
	if st.CacheTTL != "" {
		usage["cache_ttl"] = st.CacheTTL
	}
	return usage
}
