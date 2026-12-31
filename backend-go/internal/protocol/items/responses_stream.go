package respitems

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

// ResponsesOutputCollector 只归并协议事件，不负责读取、交付或持久化。
// 每个 output item 和 content/summary part 各自持有状态，ID 与 index 作为同一条目的别名。
type ResponsesOutputCollector struct {
	entries  []*responseOutputEntry
	aliases  map[string]*responseOutputEntry
	output   []types.ResponsesItem
	terminal bool
	err      error
}
type responseOutputEntry struct {
	raw      map[string]interface{}
	parts    map[string]map[int]map[string]interface{}
	done     bool
	index    int
	hasIndex bool
}

func NewResponsesOutputCollector() *ResponsesOutputCollector {
	return &ResponsesOutputCollector{aliases: make(map[string]*responseOutputEntry)}
}
func (c *ResponsesOutputCollector) Consume(data map[string]interface{}) error {
	if c.err != nil {
		return c.err
	}
	c.err = c.consume(data)
	return c.err
}

// ConsumeJSON 消费单条 Responses SSE data JSON，为高频文本/参数 delta 提供零 map 反射的快路径。
func (c *ResponsesOutputCollector) ConsumeJSON(payload string) error {
	if c.err != nil {
		return c.err
	}
	if handled, err := c.tryConsumeDeltaJSON(payload); handled {
		c.err = err
		return err
	}
	var data map[string]interface{}
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		c.err = err
		return err
	}
	c.err = c.consume(data)
	return c.err
}

func (c *ResponsesOutputCollector) tryConsumeDeltaJSON(payload string) (bool, error) {
	if strings.Contains(payload, `\u`) || !gjson.Valid(payload) {
		return false, nil
	}
	root := gjson.Parse(payload)
	if !root.IsObject() {
		return false, nil
	}
	typeRes := root.Get("type")
	if typeRes.Exists() && typeRes.Type != gjson.String {
		return false, nil
	}
	kind := typeRes.Str
	switch kind {
	case "response.completed", "response.incomplete",
		"response.reasoning_text.delta", "response.reasoning_text.done",
		"response.output_item.added", "response.output_item.done",
		"response.output_text.done", "response.content_part.added", "response.content_part.done", "response.refusal.done",
		"response.reasoning_summary_text.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.function_call_arguments.done", "response.custom_tool_call_input.done":
		return false, nil
	case "response.output_text.delta", "response.refusal.delta",
		"response.reasoning_summary_text.delta",
		"response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		// 继续走下方快路径
	default:
		// 未参与输出归并的事件（如 response.created / response.in_progress / ping）直接跳过。
		return true, nil
	}

	if root.Get("item").Exists() || root.Get("part").Exists() || root.Get("call_id").Exists() {
		return false, nil
	}
	deltaRes := root.Get("delta")
	if deltaRes.Type != gjson.String {
		return false, nil
	}

	// 定位已注册的条目；若任一别名尚未登记或出现冲突，回退通用路径保持完整建项与校验语义。
	var entry *responseOutputEntry
	hasIdent := false
	if outIdxRes := root.Get("output_index"); outIdxRes.Exists() {
		if outIdxRes.Type != gjson.Number {
			return false, nil
		}
		f := outIdxRes.Num
		idx := int(f)
		if idx < 0 || float64(idx) != f {
			return false, nil
		}
		found := c.aliases[outputIndexAliasKey(idx)]
		if found == nil {
			return false, nil
		}
		entry = found
		hasIdent = true
	}
	if itemIDRes := root.Get("item_id"); itemIDRes.Exists() && itemIDRes.Type != gjson.Null {
		if itemIDRes.Type != gjson.String {
			return false, nil
		}
		if itemIDRes.Str != "" {
			found := c.aliases["id:"+itemIDRes.Str]
			if found == nil || (entry != nil && entry != found) {
				return false, nil
			}
			entry = found
			hasIdent = true
		}
	}
	if !hasIdent || entry == nil {
		return false, nil
	}

	switch kind {
	case "response.function_call_arguments.delta":
		setCollectedText(entry.raw, "arguments", deltaRes.Str, true)
		return true, nil
	case "response.custom_tool_call_input.delta":
		setCollectedText(entry.raw, "input", deltaRes.Str, true)
		return true, nil
	}

	section, indexField := "content", "content_index"
	if kind == "response.reasoning_summary_text.delta" {
		section, indexField = "summary", "summary_index"
	}
	partIndex := 0
	if idxRes := root.Get(indexField); idxRes.Exists() && idxRes.Type != gjson.Null {
		if idxRes.Type != gjson.Number {
			return false, nil
		}
		f := idxRes.Num
		idx := int(f)
		if idx < 0 || float64(idx) != f {
			return false, nil
		}
		partIndex = idx
	}
	if entry.parts[section] == nil {
		entry.parts[section] = make(map[int]map[string]interface{})
	}
	part := entry.parts[section][partIndex]
	if part == nil {
		part = map[string]interface{}{"type": "output_text", "text": ""}
		if section == "summary" {
			part["type"] = "summary_text"
		}
		entry.parts[section][partIndex] = part
	}
	field := "text"
	if kind == "response.refusal.delta" {
		field = "refusal"
		part["type"] = "refusal"
		delete(part, "text")
	}
	setCollectedText(part, field, deltaRes.Str, true)
	return true, nil
}

// CompletedOutput 只允许从完整、连续且已通过工具校验的条目恢复成功终态。
// Items 在断流时可以返回完成的前缀，该前缀不能充当整轮输出。
func (c *ResponsesOutputCollector) CompletedOutput() ([]types.ResponsesItem, error) {
	items, err := c.Items()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 || len(items) != len(c.entries) {
		return nil, fmt.Errorf("Responses 完成事件缺少 output，无法从完整条目恢复")
	}
	for _, item := range items {
		if item.Type == "message" {
			parts, ok := item.Content.([]interface{})
			if !ok || len(parts) == 0 {
				return nil, fmt.Errorf("Responses 完成条目缺少消息内容")
			}
		}
	}
	return items, nil
}

func (c *ResponsesOutputCollector) consumeTerminal(data map[string]interface{}, incomplete bool) error {
	response, ok := data["response"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("Responses 终态缺少 response 对象")
	}
	raw, exists := response["output"]
	if raw == nil && !incomplete {
		items, err := c.CompletedOutput()
		if err != nil {
			return err
		}
		c.output = items
	} else if exists {
		output, ok := raw.([]interface{})
		if !ok {
			return fmt.Errorf("Responses 终态 output 必须是数组")
		}
		items := make([]types.ResponsesItem, 0, len(output))
		for _, raw := range output {
			item, err := types.ParseResponsesItem(raw)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		var err error
		c.output, err = ResponsesHistoryOutput(items, incomplete)
		if err != nil {
			return err
		}
	}
	c.terminal = true
	return nil
}

func (c *ResponsesOutputCollector) consume(data map[string]interface{}) error {
	kind, _ := data["type"].(string)
	if kind == "response.completed" || kind == "response.incomplete" {
		return c.consumeTerminal(data, kind == "response.incomplete")
	}
	itemMap, _ := data["item"].(map[string]interface{})
	itemKind := ""
	switch kind {
	case "response.output_item.added", "response.output_item.done":
		if itemMap == nil {
			return fmt.Errorf("%s 缺少 item", kind)
		}
		itemKind, _ = itemMap["type"].(string)
	case "response.content_part.added", "response.content_part.done":
		part, _ := data["part"].(map[string]interface{})
		itemKind = "message"
		if part["type"] == "reasoning_text" {
			itemKind = "reasoning"
		}
	case "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done":
		itemKind = "message"
	case "response.reasoning_text.delta", "response.reasoning_text.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		itemKind = "reasoning"
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		itemKind = "function_call"
	case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		itemKind = "custom_tool_call"
	default:
		return nil
	}
	entry, err := c.entry(data, itemMap, itemKind)
	if err != nil {
		return err
	}
	if itemMap != nil {
		// added/done 都是同一条目的快照；只覆盖实际出现的字段，保留扩展业务字段。
		for key, value := range itemMap {
			entry.raw[key] = value
			if key == "content" || key == "summary" {
				if kind == "response.output_item.done" {
					delete(entry.parts, key)
					continue
				}
				if parts, ok := value.([]interface{}); ok {
					entry.parts[key] = make(map[int]map[string]interface{})
					for index, raw := range parts {
						part, ok := raw.(map[string]interface{})
						if !ok {
							return fmt.Errorf("Responses %s 分片必须是对象", key)
						}
						entry.parts[key][index] = part
					}
					delete(entry.raw, key)
				}
			}
		}
		if kind == "response.output_item.done" {
			entry.done = entry.raw["status"] == nil || entry.raw["status"] == "completed"
			if entry.done {
				item, err := entry.item()
				if err != nil {
					return err
				}
				return validateCollectedItem(item)
			}
		}
		return nil
	}
	if strings.Contains(kind, "function_call_arguments") || strings.Contains(kind, "custom_tool_call_input") {
		field := "arguments"
		if itemKind == "custom_tool_call" {
			field = "input"
		}
		delta := strings.HasSuffix(kind, ".delta")
		valueField := "delta"
		if !delta {
			valueField = field
		}
		value, ok := data[valueField].(string)
		if !ok {
			return fmt.Errorf("%s 的 %s 必须是字符串", kind, valueField)
		}
		setCollectedText(entry.raw, field, value, delta)
		return nil
	}
	section, indexField, partType := "content", "content_index", "output_text"
	if strings.HasPrefix(kind, "response.reasoning_summary_") {
		section, indexField, partType = "summary", "summary_index", "summary_text"
	} else if itemKind == "reasoning" {
		partType = "reasoning_text"
	}
	index, err := responsePartIndex(data[indexField], indexField)
	if err != nil {
		return err
	}
	if entry.parts[section] == nil {
		entry.parts[section] = make(map[int]map[string]interface{})
	}
	part := entry.parts[section][index]
	if part == nil {
		part = map[string]interface{}{"type": partType, "text": ""}
		entry.parts[section][index] = part
	}
	if rawPart, ok := data["part"].(map[string]interface{}); ok {
		for key, value := range rawPart {
			part[key] = value
		}
		return nil
	}
	field := "text"
	if strings.Contains(kind, "refusal") {
		field = "refusal"
		part["type"] = "refusal"
		delete(part, "text")
	}
	delta := strings.HasSuffix(kind, ".delta")
	valueField := field
	if delta {
		valueField = "delta"
	}
	value, ok := data[valueField].(string)
	if !ok {
		return fmt.Errorf("%s 的 %s 必须是字符串", kind, valueField)
	}
	setCollectedText(part, field, value, delta)
	return nil
}

// 流式片段追加到可增长的缓冲区，快照覆盖同一字段时直接丢弃旧缓冲。
func setCollectedText(fields map[string]interface{}, field, value string, delta bool) {
	if !delta {
		fields[field] = value
		return
	}
	buffer, ok := fields[field].(*strings.Builder)
	if !ok {
		buffer = new(strings.Builder)
		if previous, ok := fields[field].(string); ok {
			buffer.WriteString(previous)
		}
		fields[field] = buffer
	}
	buffer.WriteString(value)
}
