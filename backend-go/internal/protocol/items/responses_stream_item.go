package respitems

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

var indexAliasKeys = [...]string{
	"index:0", "index:1", "index:2", "index:3", "index:4", "index:5", "index:6", "index:7",
	"index:8", "index:9", "index:10", "index:11", "index:12", "index:13", "index:14", "index:15",
	"index:16", "index:17", "index:18", "index:19", "index:20", "index:21", "index:22", "index:23",
	"index:24", "index:25", "index:26", "index:27", "index:28", "index:29", "index:30", "index:31",
}

func outputIndexAliasKey(index int) string {
	if index >= 0 && index < len(indexAliasKeys) {
		return indexAliasKeys[index]
	}
	return "index:" + strconv.Itoa(index)
}

func (c *ResponsesOutputCollector) entry(data, item map[string]interface{}, kind string) (*responseOutputEntry, error) {
	var keysBuf [5]string
	keys := keysBuf[:0]
	hasOutputIndex := false
	outputIndex := 0
	if value, exists := data["output_index"]; exists {
		index, err := responsePartIndex(value, "output_index")
		if err != nil {
			return nil, err
		}
		hasOutputIndex = true
		outputIndex = index
		keys = append(keys, outputIndexAliasKey(index))
	}

	var idVal, callIDVal string
	checkIdent := func(field, prefix string, raw interface{}, target *string) error {
		if raw == nil {
			return nil
		}
		value, ok := raw.(string)
		if !ok {
			return fmt.Errorf("Responses %s 必须是字符串", field)
		}
		if value == "" {
			return nil
		}
		if *target != "" && *target != value {
			return fmt.Errorf("Responses 同一事件的 %s 不一致", field)
		}
		*target = value
		keys = append(keys, prefix+value)
		return nil
	}
	if err := checkIdent("item_id", "id:", data["item_id"], &idVal); err != nil {
		return nil, err
	}
	if item != nil {
		if err := checkIdent("item.id", "id:", item["id"], &idVal); err != nil {
			return nil, err
		}
	}
	if err := checkIdent("call_id", "call_id:", data["call_id"], &callIDVal); err != nil {
		return nil, err
	}
	if item != nil {
		if err := checkIdent("item.call_id", "call_id:", item["call_id"], &callIDVal); err != nil {
			return nil, err
		}
	}

	var entry *responseOutputEntry
	for _, key := range keys {
		if found := c.aliases[key]; found != nil {
			if entry != nil && entry != found {
				return nil, fmt.Errorf("Responses item 身份指向不同条目")
			}
			entry = found
		}
	}
	if entry == nil && len(keys) == 0 {
		for _, candidate := range c.entries {
			if candidate.raw["type"] == kind {
				if entry != nil {
					return nil, fmt.Errorf("Responses 增量缺少唯一 item 身份")
				}
				entry = candidate
			}
		}
	}
	if entry == nil {
		entry = &responseOutputEntry{raw: map[string]interface{}{"type": kind}, parts: make(map[string]map[int]map[string]interface{})}
		if kind == "message" {
			entry.raw["role"] = "assistant"
		}
		c.entries = append(c.entries, entry)
	}
	if previous, _ := entry.raw["type"].(string); previous != kind {
		return nil, fmt.Errorf("Responses item 类型由 %q 变为 %q", previous, kind)
	}
	if idVal != "" {
		if previous, _ := entry.raw["id"].(string); previous != "" && previous != idVal {
			return nil, fmt.Errorf("Responses item 的 id 发生变化")
		}
		entry.raw["id"] = idVal
	}
	if callIDVal != "" {
		if previous, _ := entry.raw["call_id"].(string); previous != "" && previous != callIDVal {
			return nil, fmt.Errorf("Responses item 的 call_id 发生变化")
		}
		entry.raw["call_id"] = callIDVal
	}
	if hasOutputIndex {
		if entry.hasIndex && entry.index != outputIndex {
			return nil, fmt.Errorf("Responses item 的 output_index 发生变化")
		}
		entry.index, entry.hasIndex = outputIndex, true
	}
	for _, key := range keys {
		c.aliases[key] = entry
	}
	if value, ok := data["call_id"].(string); ok && value != "" {
		entry.raw["call_id"] = value
	}
	if value, ok := data["name"].(string); ok && value != "" {
		entry.raw["name"] = value
	}
	if id, ok := data["item_id"].(string); ok && id != "" {
		entry.raw["id"] = id
	}
	return entry, nil
}

func (e *responseOutputEntry) item() (types.ResponsesItem, error) {
	raw := collectedFieldsSnapshot(e.raw)
	for section, parts := range e.parts {
		if snapshot, exists := raw[section]; exists {
			if list, ok := snapshot.([]interface{}); !ok || len(list) > 0 {
				continue
			}
		}
		indices := make([]int, 0, len(parts))
		for index := range parts {
			indices = append(indices, index)
		}
		sort.Ints(indices)
		values := make([]interface{}, 0, len(parts))
		for _, index := range indices {
			values = append(values, collectedFieldsSnapshot(parts[index]))
		}
		raw[section] = values
	}
	return types.ParseResponsesItem(raw)
}

func collectedFieldsSnapshot(fields map[string]interface{}) map[string]interface{} {
	snapshot := make(map[string]interface{}, len(fields))
	for key, value := range fields {
		if buffer, ok := value.(*strings.Builder); ok {
			value = buffer.String()
		}
		snapshot[key] = value
	}
	return snapshot
}

func responsePartIndex(value interface{}, field string) (int, error) {
	if value == nil && field != "output_index" {
		return 0, nil
	}
	var integer int64
	switch number := value.(type) {
	case json.Number:
		parsed, err := number.Int64()
		if err != nil {
			return 0, fmt.Errorf("Responses %s 必须是非负整数: %w", field, err)
		}
		integer = parsed
	case float64:
		integer = int64(number)
		if number != float64(integer) {
			return 0, fmt.Errorf("Responses %s 必须是非负整数", field)
		}
	default:
		return 0, fmt.Errorf("Responses %s 必须是非负整数", field)
	}
	if integer < 0 || int64(int(integer)) != integer {
		return 0, fmt.Errorf("Responses %s 超出有效范围", field)
	}
	return int(integer), nil
}
