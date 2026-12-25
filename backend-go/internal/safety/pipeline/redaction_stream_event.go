package pipeline

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

type streamSafetyBoundary struct {
	terminal     bool
	branches     []string
	stoppedTools []string
}

// 每个 SSE 事件只解析一次结束边界，避免扫描与还原重复解析整段 JSON。
type safetyEvent struct {
	boundary streamSafetyBoundary
	values   []any
}

func parseSafetyEvent(event string, inspect func(int, map[string]any) error) (safetyEvent, error) {
	var parsed safetyEvent
	lineIndex := -1
	for line := range strings.SplitSeq(event, "\n") {
		lineIndex++
		payload, ok := codec.ParseSSEDataLine(line)
		if !ok {
			continue
		}
		var value any
		switch payload {
		case codec.SSEDoneMarker:
			parsed.boundary.terminal = true
		case "":
		default:
			decoder := json.NewDecoder(strings.NewReader(payload))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return safetyEvent{}, wrapContentSafetyHookError(fmt.Errorf("解析待检查 SSE 数据失败: %w", err))
			}
			if _, err := decoder.Token(); err != io.EOF {
				return safetyEvent{}, wrapContentSafetyHookError(fmt.Errorf("SSE 数据包含无效尾部"))
			}
			if data, ok := value.(map[string]any); ok {
				if inspect != nil {
					if err := inspect(lineIndex, data); err != nil {
						return safetyEvent{}, err
					}
				}
				parsed.boundary.observe(data)
			}
		}
		parsed.values = append(parsed.values, value)
	}
	return parsed, nil
}

func (boundary *streamSafetyBoundary) observe(data map[string]any) {
	switch data["type"] {
	case "message_stop", "response.completed", "response.incomplete":
		boundary.terminal = true
	case "content_block_stop":
		boundary.stoppedTools = append(boundary.stoppedTools, "messages.content_block."+strings.TrimSpace(fmt.Sprint(data["index"])))
	case "response.output_item.done":
		item, _ := data["item"].(map[string]interface{})
		if item["type"] == "function_call" || item["type"] == "custom_tool_call" || item["type"] == "tool_search_call" {
			for _, field := range []string{"output_index", "item_id", "call_id"} {
				if value, exists := data[field]; exists {
					boundary.stoppedTools = append(boundary.stoppedTools, "responses.tool."+strings.TrimSpace(fmt.Sprint(value)))
					break
				}
			}
		}
	}
	// 只结束声明 finish 的候选，其他候选可能仍在接收半段参数。
	for _, field := range []string{"choices", "candidates"} {
		items, _ := data[field].([]any)
		finishField := "finish_reason"
		if field == "candidates" {
			finishField = "finishReason"
		}
		for index, value := range items {
			item, _ := value.(map[string]any)
			if reason, ok := item[finishField].(string); ok && reason != "" {
				boundary.branches = append(boundary.branches, streamBranchKey(field, item["index"], index))
			}
		}
	}
}

func streamBranchKey(field string, index any, fallback int) string {
	var part string
	switch v := index.(type) {
	case nil:
	case json.Number:
		part = strings.TrimSpace(v.String())
	case int:
		part = strconv.Itoa(v)
	case int64:
		part = strconv.FormatInt(v, 10)
	case string:
		part = strings.TrimSpace(v)
	default:
		part = strings.TrimSpace(fmt.Sprint(v))
	}
	if part == "" {
		part = strconv.Itoa(fallback)
	}
	if field == "choices" {
		return "chat.choice." + part + "."
	}
	if field == "candidates" {
		return "gemini.candidate." + part + "."
	}
	return ""
}
