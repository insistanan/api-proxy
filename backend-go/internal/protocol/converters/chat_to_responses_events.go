// Chat → Responses 流事件收尾：内容块关闭与 completed 事件构造。
package converters

import (
	"fmt"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

func (st *chatToResponsesState) closeReasoningBlock() []sse.Event {
	if !st.ReasoningActive {
		return nil
	}
	st.ReasoningActive = false
	text := st.ReasoningBuf.String()
	item := responseReasoningItem(st.ReasoningItemID, "completed", text, "", true)
	return st.events.closeReasoning(0, st.ReasoningItemID, text, item)
}

func (st *chatToResponsesState) closeTextBlock() []sse.Event {
	if !st.InTextBlock {
		return nil
	}
	st.InTextBlock = false
	text := st.TextBuf.String()
	item := responseTextItem(st.CurrentMsgID, st.Completion.Status, text, true)
	return st.events.closeText(st.textOutputIndex(), st.CurrentMsgID, text, item)
}

func (st *chatToResponsesState) closeFuncBlocks() []sse.Event {
	if !st.InFuncBlock {
		return nil
	}
	st.InFuncBlock = false
	var out []sse.Event
	for _, idx := range sortedResponseIndices(st.Tools) {
		tool := st.Tools[idx]
		if !tool.added {
			st.Err = fmt.Errorf("%w：Chat 工具 index=%d 结束时缺少调用 ID 或名称", codec.ErrInvalidEvent, idx)
			return nil
		}
		args := tool.args.String()
		if _, err := restoreResponseToolItem(types.ResponsesItem{Type: "function_call", Name: tool.name, CallID: tool.id, Arguments: args}, st.CustomTools); err != nil {
			st.Err = fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
			return nil
		}
		id, kind, name, namespace, execution, value := classifyChatToolCall(tool.name, tool.id, args, st.CustomTools)
		index := st.toolOutputIndex(idx)
		switch kind {
		case "custom_tool_call":
			out = append(out, st.events.customInputDone(index, id, value))
		case "function_call":
			doneName := name
			if doneName == "" {
				doneName = openAIChatToolSearchName
			}
			out = append(out, st.events.functionArgsDone(index, id, doneName, args))
		}
		item := chatToolOutputItem(id, kind, name, namespace, execution, value, tool.id, st.Completion.Status)
		out = append(out, st.events.itemDone(index, item))
		st.FinishedTools = append(st.FinishedTools, item)
	}
	return out
}

func (st *chatToResponsesState) closeBlocks() []sse.Event {
	out := st.closeReasoningBlock()
	out = append(out, st.closeTextBlock()...)
	return append(out, st.closeFuncBlocks()...)
}

// generateCompletedEvents 生成完成事件
func (st *chatToResponsesState) generateCompletedEvents(originalRequestRawJSON []byte) []sse.Event {
	if st.Completed || st.Failed || st.Err != nil || st.FirstChunk {
		return nil
	}
	st.Completed = true
	out := st.closeBlocks()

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

	echoResponsesRequest(resp, originalRequestRawJSON, true)
	if outputs := st.buildCompletedOutputs(); len(outputs) > 0 {
		resp["output"] = outputs
	}
	resp["usage"] = st.usage.wire(st.ReasoningBuf.Len(), false)

	return append(out, st.events.lifecycle("response."+st.Completion.Status, resp))
}

// buildCompletedOutputs 保持 reasoning、message、tool 的旧顺序。
func (st *chatToResponsesState) buildCompletedOutputs() []any {
	var outputs []any
	status := st.Completion.Status
	if st.ReasoningPartAdded {
		outputs = append(outputs, responseReasoningItem(st.ReasoningItemID, status, st.ReasoningBuf.String(), "", true))
	}
	if st.CurrentMsgID != "" {
		outputs = append(outputs, responseTextItem(st.CurrentMsgID, status, st.TextBuf.String(), true))
	}
	return append(outputs, st.FinishedTools...)
}
