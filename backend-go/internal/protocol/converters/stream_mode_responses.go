package converters

import "fmt"

func emitResponsesJSONStream(payload map[string]any, emit func(string, any) error) error {
	status, _ := payload["status"].(string)
	if status != "completed" && status != "incomplete" {
		return fmt.Errorf("Responses 完整响应缺少终态: %v", payload["status"])
	}
	if _, ok := payload["output"].([]any); !ok {
		return fmt.Errorf("Responses 完整响应缺少 output 数组")
	}
	sequence := 0
	event := func(kind string, fields map[string]any) error {
		fields["type"], fields["sequence_number"] = kind, sequence
		sequence++
		return emit(kind, fields)
	}
	start := cloneStreamMap(payload)
	start["status"], start["output"], start["usage"] = "in_progress", []any{}, nil
	if err := event("response.created", map[string]any{"response": start}); err != nil {
		return err
	}
	if err := event("response.in_progress", map[string]any{"response": start}); err != nil {
		return err
	}
	for index, raw := range streamArray(payload["output"]) {
		item, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("Responses output[%d] 必须是对象", index)
		}
		added := cloneStreamMap(item)
		added["status"] = "in_progress"
		switch item["type"] {
		case "message":
			added["content"] = []any{}
		case "reasoning":
			added["summary"] = []any{}
		case "function_call":
			added["arguments"] = ""
		case "custom_tool_call":
			added["input"] = ""
		}
		if err := event("response.output_item.added", map[string]any{"output_index": index, "item": added}); err != nil {
			return err
		}
		field := "content"
		if item["type"] == "reasoning" {
			field = "summary"
		}
		for partIndex, rawPart := range streamArray(item[field]) {
			part, ok := rawPart.(map[string]any)
			if !ok {
				return fmt.Errorf("Responses %s[%d] 必须是对象", field, partIndex)
			}
			partPrefix, indexKey := "response.content_part", "content_index"
			deltaPrefix := "response.output_text"
			if field == "summary" {
				partPrefix, indexKey, deltaPrefix = "response.reasoning_summary_part", "summary_index", "response.reasoning_summary_text"
			} else if part["type"] == "refusal" {
				deltaPrefix = "response.refusal"
			}
			fields := func() map[string]any {
				return map[string]any{"output_index": index, "item_id": item["id"], indexKey: partIndex}
			}
			partStart := cloneStreamMap(part)
			textKey := "text"
			if part["type"] == "refusal" {
				textKey = "refusal"
			}
			partStart[textKey] = ""
			values := fields()
			values["part"] = partStart
			if err := event(partPrefix+".added", values); err != nil {
				return err
			}
			if text, ok := part[textKey].(string); ok {
				values = fields()
				values["delta"] = text
				if err := event(deltaPrefix+".delta", values); err != nil {
					return err
				}
				values = fields()
				values[textKey] = text
				if err := event(deltaPrefix+".done", values); err != nil {
					return err
				}
			}
			values = fields()
			values["part"] = part
			if err := event(partPrefix+".done", values); err != nil {
				return err
			}
		}
		if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
			prefix, field := "response.function_call_arguments", "arguments"
			if item["type"] == "custom_tool_call" {
				prefix, field = "response.custom_tool_call_input", "input"
			}
			if err := event(prefix+".delta", map[string]any{"output_index": index, "item_id": item["id"], "delta": item[field]}); err != nil {
				return err
			}
			if err := event(prefix+".done", map[string]any{"output_index": index, "item_id": item["id"], field: item[field]}); err != nil {
				return err
			}
		}
		if err := event("response.output_item.done", map[string]any{"output_index": index, "item": item}); err != nil {
			return err
		}
	}
	return event("response."+status, map[string]any{"response": payload})
}
