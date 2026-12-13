package respitems

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

// MergeResponsesItemsDedup 仅裁剪可证明的历史重放。无法匹配的内容作为增量保留；
// compaction 是协议明确规定的历史根，不使用角色、条数或正文形态猜测边界。
func MergeResponsesItemsDedup(history, current []types.ResponsesItem) []types.ResponsesItem {
	if ResponsesItemsContainCompaction(current) {
		return append([]types.ResponsesItem(nil), current...)
	}
	start, ok := ResponsesItemsPrefixMatch(history, current)
	if !ok {
		start = 0
	}
	merged := make([]types.ResponsesItem, 0, len(history)+len(current)-start)
	merged = append(merged, history...)
	return append(merged, current[start:]...)
}

// ResponsesItemsPrefixMatch 返回 current 中已存在于历史内的完整前缀长度。
// 客户端可以省略服务端 reasoning；显式重放的 reasoning 则必须逐项相等。
func ResponsesItemsPrefixMatch(history, current []types.ResponsesItem) (int, bool) {
	if len(history) == 0 || len(current) == 0 {
		return 0, false
	}
	// 匹配必须覆盖整个历史后缀，只有 reasoning 可以省略。
	// 先排除普通条目数已超过本轮输入的后缀，避免增量请求反复编码整段旧历史。
	remaining := 0
	for index := range history {
		if !isResponsesReasoningItem(history[index]) {
			remaining++
		}
	}
	if remaining == 0 {
		return 0, false
	}
	// 惰性缓存每个条目的规范化结果，避免不同候选起点重复 Marshal+Decode 同一条目。
	histCanon := make([]map[string]interface{}, len(history))
	curCanon := make([]map[string]interface{}, len(current))
	getHist := func(idx int) (map[string]interface{}, bool) {
		if histCanon[idx] != nil {
			return histCanon[idx], true
		}
		c, err := canonicalResponsesItem(history[idx])
		if err != nil {
			return nil, false
		}
		histCanon[idx] = c
		return c, true
	}
	getCur := func(idx int) (map[string]interface{}, bool) {
		if curCanon[idx] != nil {
			return curCanon[idx], true
		}
		c, err := canonicalResponsesItem(current[idx])
		if err != nil {
			return nil, false
		}
		curCanon[idx] = c
		return c, true
	}
	for start := range history {
		if remaining == 0 {
			break
		}
		canFit := remaining <= len(current)
		if !isResponsesReasoningItem(history[start]) {
			remaining--
		}
		if !canFit {
			continue
		}
		end, stable, ok := matchResponsesPrefix(history, start, current, getHist, getCur)
		if ok && (start == 0 || stable) {
			return end, true
		}
	}
	return 0, false
}

// canonicalItemQuickCompatible 在昂贵的 JSON 规范化之前，按等价类型与角色快速排除不可能相等的条目。
func canonicalItemQuickCompatible(a, b types.ResponsesItem) bool {
	typeA := a.Type
	if typeA == "tool_call" && a.ToolUse != nil {
		typeA = "function_call"
	} else if typeA == "" || typeA == "text" {
		typeA = "message"
	}
	typeB := b.Type
	if typeB == "tool_call" && b.ToolUse != nil {
		typeB = "function_call"
	} else if typeB == "" || typeB == "text" {
		typeB = "message"
	}
	if typeA != typeB {
		return false
	}
	if typeA == "message" {
		roleA := a.Role
		if roleA == "" {
			roleA = "user"
		}
		roleB := b.Role
		if roleB == "" {
			roleB = "user"
		}
		return roleA == roleB
	}
	return true
}

func matchResponsesPrefix(
	history []types.ResponsesItem,
	start int,
	current []types.ResponsesItem,
	getHist func(int) (map[string]interface{}, bool),
	getCur func(int) (map[string]interface{}, bool),
) (end int, stable, ok bool) {
	matched := 0
	for hi := start; hi < len(history); hi++ {
		previous := history[hi]
		// 只允许省略历史推理，不能略过客户端显式提供的不同推理。
		if isResponsesReasoningItem(previous) && (end >= len(current) || !isResponsesReasoningItem(current[end])) {
			continue
		}
		if end >= len(current) {
			return 0, false, false
		}
		next := current[end]
		if !canonicalItemQuickCompatible(previous, next) {
			return 0, false, false
		}
		a, okA := getHist(hi)
		if !okA {
			return 0, false, false
		}
		b, okB := getCur(end)
		if !okB || !reflect.DeepEqual(a, b) {
			return 0, false, false
		}
		stable = stable || previous.ID != "" && previous.ID == next.ID || previous.CallID != "" && previous.CallID == next.CallID
		if !isResponsesReasoningItem(previous) {
			matched++
		}
		end++
	}
	return end, stable, matched > 0
}

// ResponsesItemsPrefixMatchRaw 共用同一比较规则，返回原始数组的下标供调用方裁剪。
func ResponsesItemsPrefixMatchRaw(history []types.ResponsesItem, raw []json.RawMessage) (int, bool) {
	if len(history) == 0 || len(raw) == 0 {
		return 0, false
	}
	current := make([]types.ResponsesItem, len(raw))
	for index := range raw {
		if err := json.Unmarshal(raw[index], &current[index]); err != nil {
			return 0, false
		}
	}
	return ResponsesItemsPrefixMatch(history, current)
}

func isResponsesReasoningItem(item types.ResponsesItem) bool { return item.Type == "reasoning" }

func IsResponsesCompactionType(typ string) bool {
	typ = strings.ToLower(strings.TrimSpace(typ))
	return typ == "compaction" || typ == "compaction_summary"
}

// ResponsesItemsContainCompaction 判断当前 input/output 是否包含 Responses
// compaction 控制项。该 item 的 encrypted_content 通常是不透明的压缩边界，
// 不能按普通消息追加到旧历史之后。
func ResponsesItemsContainCompaction(items []types.ResponsesItem) bool {
	for _, item := range items {
		if IsResponsesCompactionType(item.Type) {
			return true
		}
	}
	return false
}

// ValidateResponsesCompactionOutput 只校验完整性，不解密或修改厂商的不透明材料。
func ValidateResponsesCompactionOutput(items []types.ResponsesItem) error {
	found := false
	for _, item := range items {
		if item.Type == "compaction_trigger" {
			return fmt.Errorf("压缩输出包含请求控制项，保留原历史")
		}
		if !IsResponsesCompactionType(item.Type) {
			continue
		}
		content, ok := item.EncryptedContent.(string)
		if !ok || strings.TrimSpace(content) == "" {
			return fmt.Errorf("压缩输出缺少有效 encrypted_content，保留原历史")
		}
		found = true
	}
	if !found {
		return fmt.Errorf("压缩请求未返回压缩块，保留原历史")
	}
	return nil
}

// ResponsesItemsFromCompactionRoot 用于 /responses 服务端自动压缩的 output，
// 丢弃压缩根之前的旧 transcript。不能用于客户端重放的 /responses/compact
// 完整窗口：该窗口的 compaction 前置消息也属于新的有效上下文。
func ResponsesItemsFromCompactionRoot(items []types.ResponsesItem) []types.ResponsesItem {
	for index := len(items) - 1; index >= 0; index-- {
		if IsResponsesCompactionType(items[index].Type) {
			return append([]types.ResponsesItem(nil), items[index:]...)
		}
	}
	return append([]types.ResponsesItem(nil), items...)
}

// ResponsesTurnItems 区分客户端完整压缩窗口与本轮服务端自动压缩。
// 客户端带 compaction 时整体保留 input；output 再次压缩时以最新根替换旧窗口。
func ResponsesTurnItems(input, output []types.ResponsesItem) []types.ResponsesItem {
	for _, item := range input {
		if item.Type == "compaction_trigger" && ResponsesItemsContainCompaction(output) {
			// V2 独立压缩交付整个新窗口，不截掉压缩块之前的有效条目。
			return append([]types.ResponsesItem(nil), output...)
		}
	}
	if ResponsesItemsContainCompaction(output) {
		return ResponsesItemsFromCompactionRoot(output)
	}
	items := make([]types.ResponsesItem, 0, len(input)+len(output))
	for _, item := range input {
		if item.Type != "compaction_trigger" {
			items = append(items, item)
		}
	}
	return append(items, output...)
}

// ResponsesItemsContainCompactionFromInput 处理 ResponsesRequest.Input 在
// json.Unmarshal 后的两种形态：string 或 []interface{}。它只用于判断是否
// 需要切换会话根，不会修改 input，也不会把不透明字段重新编码。
func ResponsesItemsContainCompactionFromInput(input interface{}) bool {
	switch value := input.(type) {
	case json.RawMessage:
		found := false
		gjson.GetBytes(value, "#.type").ForEach(func(_, item gjson.Result) bool {
			found = IsResponsesCompactionType(item.String())
			return !found
		})
		return found
	case []types.ResponsesItem:
		return ResponsesItemsContainCompaction(value)
	case []interface{}:
		for _, rawItem := range value {
			item, ok := rawItem.(map[string]interface{})
			if !ok {
				continue
			}
			typ, _ := item["type"].(string)
			if IsResponsesCompactionType(typ) {
				return true
			}
		}
	}
	return false
}

// ResponsesRawItemsContainCompaction 是原生 Responses 透传路径使用的版本。
// 原始 item 必须保留原样，这里只读取 type，不重新编码任何字段。
func ResponsesRawItemsContainCompaction(items []json.RawMessage) bool {
	for _, rawItem := range items {
		if t := gjson.GetBytes(rawItem, "type"); t.Type == gjson.String && IsResponsesCompactionType(t.String()) {
			return true
		}
	}
	return false
}

// canonicalResponsesItem 只规范协议定义的等价位置。工具参数、未知扩展字段和
// 嵌套业务对象保持完整，不能递归删除恰好叫 annotations/logprobs 的业务键。
func canonicalResponsesItem(item types.ResponsesItem) (map[string]interface{}, error) {
	if item.Type == "tool_call" && item.ToolUse != nil {
		arguments, err := json.Marshal(item.ToolUse.Input)
		if err != nil {
			return nil, err
		}
		item.Type, item.CallID, item.Name, item.Arguments = "function_call", item.ToolUse.ID, item.ToolUse.Name, string(arguments)
		item.ToolUse = nil
	}
	if item.Type == "" || item.Type == "text" {
		item.Type = "message"
	}
	if item.Type == "message" && item.Role == "" {
		item.Role = "user"
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	var result map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	delete(result, "id")
	delete(result, "status")
	if item.Type == "message" {
		result["content"] = canonicalMessageContent(result["content"])
	}
	if item.Type == "function_call" {
		if text, ok := result["arguments"].(string); ok {
			var arguments interface{}
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			if json.Valid([]byte(text)) && decoder.Decode(&arguments) == nil {
				result["arguments"] = arguments
			}
		}
	}
	return result, nil
}

func canonicalMessageContent(content interface{}) interface{} {
	blocks, ok := content.([]interface{})
	if !ok || len(blocks) == 0 {
		return content
	}
	var text strings.Builder
	for _, raw := range blocks {
		block, ok := raw.(map[string]interface{})
		if !ok || len(block) != 2 {
			return content
		}
		kind, _ := block["type"].(string)
		value, ok := block["text"].(string)
		if !ok || (kind != "input_text" && kind != "output_text" && kind != "text") {
			return content
		}
		text.WriteString(value)
	}
	return text.String()
}
