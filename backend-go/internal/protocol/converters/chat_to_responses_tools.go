package converters

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/sse"
)

// 工具名称可能晚于 ID 到达。在身份齐全前累计参数，避免先猜成 function，
// 再在完成时改成 custom 或 tool_search，导致同一次调用的事件类型发生变化。
func (st *chatToResponsesState) receiveToolCalls(calls gjson.Result) []sse.Event {
	if st.ToolAdded == nil {
		st.ToolAdded = make(map[int]bool)
		st.ToolArgumentSent = make(map[int]int)
	}
	var out []sse.Event
	for _, call := range calls.Array() {
		index := int(call.Get("index").Int())
		out = append(out, st.closeReasoningBlock()...)
		out = append(out, st.closeTextBlock()...)
		st.InFuncBlock = true
		if st.FuncArgsBuf[index] == nil {
			st.FuncArgsBuf[index] = &strings.Builder{}
		}
		if id := call.Get("id").String(); id != "" {
			if st.ToolAdded[index] && st.FuncCallIDs[index] != id {
				st.Err = fmt.Errorf("Chat 工具 index=%d 的调用 ID 在交付后改变", index)
				return nil
			}
			st.FuncCallIDs[index] = id
		}
		if name := call.Get("function.name").String(); name != "" {
			if st.ToolAdded[index] && st.FuncNames[index] != name {
				st.Err = fmt.Errorf("Chat 工具 index=%d 的名称在交付后改变", index)
				return nil
			}
			st.FuncNames[index] = name
		}
		st.FuncArgsBuf[index].WriteString(call.Get("function.arguments").String())
		if st.FuncCallIDs[index] == "" || st.FuncNames[index] == "" {
			continue
		}
		item := buildChatToolCallOutputItem(st.FuncCallIDs[index], st.FuncNames[index], "{}", st.CustomTools)
		outputIndex := index
		if st.ReasoningPartAdded {
			outputIndex++
		}
		if st.CurrentMsgID != "" {
			outputIndex++
		}
		if !st.ToolAdded[index] {
			item["status"] = "in_progress"
			if item["type"] == "function_call" {
				item["arguments"] = ""
			}
			out = append(out, sse.Event{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
				Type: "response.output_item.added", SequenceNumber: st.seqNext(), OutputIndex: outputIndex, Item: item,
			}})
			st.ToolAdded[index] = true
		}
		// custom 的 input 和 tool_search 的对象参数必须在 JSON 完整后交付。
		if item["type"] != "function_call" {
			continue
		}
		arguments := st.FuncArgsBuf[index].String()
		if sent := st.ToolArgumentSent[index]; sent < len(arguments) {
			// item["id"] 由 classifyChatToolCall 构造，恒为 string；断言失败直接 panic（代码缺陷）。
			itemID := item["id"].(string)
			out = append(out, sse.Event{Name: "response.function_call_arguments.delta", Payload: sse.ResponsesFunctionCallArgsDelta{
				Type: "response.function_call_arguments.delta", SequenceNumber: st.seqNext(),
				ItemID: itemID, OutputIndex: outputIndex, Delta: arguments[sent:],
			}})
			st.ToolArgumentSent[index] = len(arguments)
		}
	}
	return out
}
