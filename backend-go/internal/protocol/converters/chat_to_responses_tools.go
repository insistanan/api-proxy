package converters

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
)

type chatStreamTool struct {
	id, name string
	args     strings.Builder
	added    bool
	sent     int
}

func (st *chatToResponsesState) toolOutputIndex(index int) int {
	index += st.textOutputIndex()
	if st.CurrentMsgID != "" {
		index++
	}
	return index
}

// 身份齐全前只累积参数，避免先发 function，再改成 custom 或 tool_search。
func (st *chatToResponsesState) receiveToolCalls(calls gjson.Result) []sse.Event {
	var out []sse.Event
	for _, call := range calls.Array() {
		index := int(call.Get("index").Int())
		out = append(out, st.closeReasoningBlock()...)
		out = append(out, st.closeTextBlock()...)
		st.InFuncBlock = true
		tool := st.Tools[index]
		if tool == nil {
			tool = &chatStreamTool{}
			st.Tools[index] = tool
		}
		if id := call.Get("id").String(); id != "" {
			if tool.added && tool.id != id {
				st.Err = fmt.Errorf("%w：Chat 工具 index=%d 的调用 ID 在交付后改变", codec.ErrInvalidEvent, index)
				return nil
			}
			tool.id = id
		}
		if name := call.Get("function.name").String(); name != "" {
			if tool.added && tool.name != name {
				st.Err = fmt.Errorf("%w：Chat 工具 index=%d 的名称在交付后改变", codec.ErrInvalidEvent, index)
				return nil
			}
			tool.name = name
		}
		tool.args.WriteString(call.Get("function.arguments").String())
		if tool.id == "" || tool.name == "" {
			continue
		}
		id, kind, name, namespace, execution, value := classifyChatToolCall(tool.name, tool.id, "{}", st.CustomTools)
		outputIndex := st.toolOutputIndex(index)
		if !tool.added {
			if kind == "function_call" {
				value = ""
			}
			item := chatToolOutputItem(id, kind, name, namespace, execution, value, tool.id, "in_progress")
			out = append(out, st.events.itemAdded(outputIndex, item))
			tool.added = true
		}
		if kind == "function_call" && tool.sent < tool.args.Len() {
			out = append(out, st.events.functionArgsDelta(outputIndex, id, tool.args.String()[tool.sent:]))
			tool.sent = tool.args.Len()
		}
	}
	return out
}
