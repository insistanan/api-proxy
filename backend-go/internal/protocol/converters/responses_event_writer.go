package converters

import (
	"encoding/json"
	"slices"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/sse"
)

// Chat 额外发出 part 事件并在 item 中保留原始推理正文。
type responsesEvents struct {
	seq       int
	richParts bool
}

func (w *responsesEvents) next() int {
	w.seq++
	return w.seq
}

func (w *responsesEvents) lifecycle(name string, response map[string]any) sse.Event {
	return sse.Event{Name: name, Payload: sse.ResponsesLifecycle{Type: name, SequenceNumber: w.next(), Response: response}}
}

func (w *responsesEvents) itemAdded(index int, item any) sse.Event {
	const name = "response.output_item.added"
	return sse.Event{Name: name, Payload: sse.ResponsesOutputItemAdded{Type: name, SequenceNumber: w.next(), OutputIndex: index, Item: item}}
}

func (w *responsesEvents) itemDone(index int, item any) sse.Event {
	const name = "response.output_item.done"
	return sse.Event{Name: name, Payload: sse.ResponsesOutputItemDone{Type: name, SequenceNumber: w.next(), OutputIndex: index, Item: item}}
}

func responseTextPart(text string, details bool) map[string]any {
	part := map[string]any{"type": "output_text", "text": text}
	if details {
		part["annotations"], part["logprobs"] = []any{}, []any{}
	}
	return part
}

func responseTextItem(id, status, text string, details bool) map[string]any {
	return map[string]any{"id": id, "type": "message", "status": status, "role": "assistant",
		"content": []any{responseTextPart(text, details)}}
}

func responseReasoningItem(id, status, text, signature string, details bool) map[string]any {
	item := map[string]any{"id": id, "type": "reasoning", "status": status,
		"summary": []any{map[string]any{"type": "summary_text", "text": text}}}
	if details {
		item["content"] = []any{map[string]any{"type": "reasoning_text", "text": text}}
	}
	if signature != "" {
		item["encrypted_content"] = signature
	}
	return item
}

func (w *responsesEvents) openText(index int, id string) []sse.Event {
	item := map[string]any{"id": id, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}
	add := w.itemAdded(index, item)
	if !w.richParts {
		return []sse.Event{add}
	}
	const name = "response.content_part.added"
	return []sse.Event{add, {Name: name, Payload: sse.ResponsesContentPartAdded{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index,
		Part: sse.OutputTextPart{Type: "output_text", Annotations: []any{}, Logprobs: []any{}},
	}}}
}

func (w *responsesEvents) openReasoning(index int, id string) []sse.Event {
	item := map[string]any{"id": id, "type": "reasoning", "status": "in_progress", "summary": []any{}}
	add := w.itemAdded(index, item)
	if !w.richParts {
		return []sse.Event{add}
	}
	const name = "response.reasoning_summary_part.added"
	return []sse.Event{add, {Name: name, Payload: sse.ResponsesReasoningPartAdded{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index,
		Part: sse.SummaryPart{Type: "summary_text"},
	}}}
}

func (w *responsesEvents) textDelta(index int, id, delta string) sse.Event {
	const name = "response.output_text.delta"
	return sse.Event{Name: name, Payload: sse.ResponsesTextDelta{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Delta: delta,
	}}
}

func (w *responsesEvents) reasoningDelta(index int, id, delta string) sse.Event {
	const name = "response.reasoning_summary_text.delta"
	return sse.Event{Name: name, Payload: sse.ResponsesReasoningTextDelta{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Delta: delta,
	}}
}

func (w *responsesEvents) closeText(index int, id, text string, item map[string]any) []sse.Event {
	const name = "response.output_text.done"
	done := sse.Event{Name: name, Payload: sse.ResponsesTextDone{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Text: text,
	}}
	if !w.richParts {
		return []sse.Event{done, w.itemDone(index, item)}
	}
	const partName = "response.content_part.done"
	return []sse.Event{done, {Name: partName, Payload: sse.ResponsesContentPartDone{
		Type: partName, SequenceNumber: w.next(), ItemID: id, OutputIndex: index,
		Part: sse.OutputTextPart{Type: "output_text", Annotations: []any{}, Logprobs: []any{}, Text: text},
	}}, w.itemDone(index, item)}
}

func (w *responsesEvents) closeReasoning(index int, id, text string, item map[string]any) []sse.Event {
	const name = "response.reasoning_summary_text.done"
	done := sse.Event{Name: name, Payload: sse.ResponsesReasoningTextDone{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Text: text,
	}}
	if !w.richParts {
		return []sse.Event{done, w.itemDone(index, item)}
	}
	const partName = "response.reasoning_summary_part.done"
	return []sse.Event{done, {Name: partName, Payload: sse.ResponsesReasoningPartDone{
		Type: partName, SequenceNumber: w.next(), ItemID: id, OutputIndex: index,
		Part: sse.SummaryPart{Type: "summary_text", Text: text},
	}}, w.itemDone(index, item)}
}

func (w *responsesEvents) functionArgsDelta(index int, id, delta string) sse.Event {
	const name = "response.function_call_arguments.delta"
	return sse.Event{Name: name, Payload: sse.ResponsesFunctionCallArgsDelta{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Delta: delta,
	}}
}

func (w *responsesEvents) functionArgsDone(index int, id, toolName, args string) sse.Event {
	const name = "response.function_call_arguments.done"
	return sse.Event{Name: name, Payload: sse.ResponsesFunctionCallArgsDone{
		Type: name, SequenceNumber: w.next(), ItemID: id, Name: toolName, OutputIndex: index, Arguments: args,
	}}
}

func (w *responsesEvents) customInputDone(index int, id string, input any) sse.Event {
	const name = "response.custom_tool_call_input.done"
	return sse.Event{Name: name, Payload: sse.ResponsesCustomToolCallInputDone{
		Type: name, SequenceNumber: w.next(), ItemID: id, OutputIndex: index, Input: input,
	}}
}

func echoResponsesRequest(resp map[string]any, raw []byte, chat bool) {
	if len(raw) == 0 {
		return
	}
	validRaw := gjson.ValidBytes(raw)
	req := gjson.ParseBytes(raw)
	if !req.IsObject() {
		return
	}
	req.ForEach(func(k, v gjson.Result) bool {
		key := k.String()
		switch key {
		case "model", "instructions", "previous_response_id":
			if chat {
				resp[key] = v.String()
			} else if validRaw && v.Raw != "" {
				resp[key] = json.RawMessage(v.Raw)
			} else {
				resp[key] = v.Value()
			}
		case "max_output_tokens":
			if chat {
				resp[key] = v.Int()
			} else if validRaw && v.Raw != "" {
				resp[key] = json.RawMessage(v.Raw)
			} else {
				resp[key] = v.Value()
			}
		case "parallel_tool_calls":
			if chat {
				resp[key] = v.Bool()
			} else if validRaw && v.Raw != "" {
				resp[key] = json.RawMessage(v.Raw)
			} else {
				resp[key] = v.Value()
			}
		case "top_p", "temperature":
			if chat {
				resp[key] = v.Float()
			} else if validRaw && v.Raw != "" {
				resp[key] = json.RawMessage(v.Raw)
			} else {
				resp[key] = v.Value()
			}
		case "reasoning", "tool_choice", "tools", "metadata":
			if validRaw && v.Raw != "" {
				resp[key] = json.RawMessage(v.Raw)
			} else {
				resp[key] = v.Value()
			}
		}
		return true
	})
}

func sortedResponseIndices[T any](entries map[int]T) []int {
	indices := make([]int, 0, len(entries))
	for index := range entries {
		indices = append(indices, index)
	}
	slices.Sort(indices)
	return indices
}
