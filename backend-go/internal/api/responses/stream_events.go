package responses

import (
	"encoding/json"
	"fmt"
	"iter"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

// 保留原始行号，缺少工具索引的旧上游仍按原行定位参数片段。
func responsesDataLines(event string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		index := 0
		for line := range strings.SplitSeq(event, "\n") {
			if payload, ok := codec.SSEDataJSON(line); ok && !yield(index, payload) {
				return
			}
			index++
		}
	}
}

// hasResponsesContent 判断 SSE 事件是否包含实质 output。
// 空壳 item（如尚未写入正文的 message/reasoning）与纯空白文本（含上游保活占位）
// 不提前退出缓冲，确保上游在产出实质内容前失败时仍可无感换渠重试；
// 真正内容或带 output 的终止事件到达后，已暂存事件会按原顺序完整写出。
func hasResponsesContent(event string) bool {
	for _, jsonStr := range responsesDataLines(event) {
		if !gjson.Valid(jsonStr) {
			continue
		}
		root := gjson.Parse(jsonStr)
		if !root.IsObject() {
			continue
		}
		eventType := root.Get("type").Str
		if isResponsesTerminalType(eventType) {
			if output := root.Get("response.output"); output.IsArray() && len(output.Array()) > 0 {
				return true
			}
		}
		switch eventType {
		case "response.image_generation_call.partial_image",
			"response.audio.delta",
			"response.audio_transcript.delta":
			return true
		case "response.output_text.delta",
			"response.refusal.delta",
			"response.reasoning_summary_text.delta",
			"response.output_json.delta":
			if strings.TrimSpace(root.Get("delta").Str) != "" {
				return true
			}
		case "response.output_text.done",
			"response.reasoning_summary_text.done":
			if strings.TrimSpace(root.Get("text").Str) != "" {
				return true
			}
		case "response.refusal.done":
			if strings.TrimSpace(root.Get("refusal").Str) != "" || strings.TrimSpace(root.Get("text").Str) != "" {
				return true
			}
		case "response.content_part.delta":
			delta := root.Get("delta")
			if delta.Type == gjson.String && strings.TrimSpace(delta.Str) != "" {
				return true
			}
			if delta.IsObject() && responsesContentPartHasContent(delta) {
				return true
			}
		case "response.function_call_arguments.delta":
			if root.Get("delta").Str != "" {
				return true
			}
		case "response.function_call_arguments.done":
			if root.Get("arguments").Str != "" {
				return true
			}
		case "response.custom_tool_call_input.delta":
			if root.Get("delta").Str != "" {
				return true
			}
		case "response.custom_tool_call_input.done":
			if root.Get("input").Str != "" {
				return true
			}
		case "response.output_item.added",
			"response.output_item.done":
			if responsesOutputItemHasContent(root.Get("item")) {
				return true
			}
		}
	}
	return false
}

func responsesOutputItemHasContent(item gjson.Result) bool {
	if !item.IsObject() {
		return false
	}
	switch itemType := item.Get("type").Str; itemType {
	case "message":
		content := item.Get("content")
		if content.Type == gjson.String {
			return strings.TrimSpace(content.Str) != ""
		}
		return responsesContentPartsHaveContent(content)
	case "reasoning":
		return item.Get("encrypted_content").Str != "" ||
			responsesContentPartsHaveContent(item.Get("summary")) ||
			responsesContentPartsHaveContent(item.Get("content"))
	case "function_call":
		return strings.TrimSpace(item.Get("name").Str) != "" || item.Get("arguments").Str != ""
	case "custom_tool_call":
		return strings.TrimSpace(item.Get("name").Str) != "" || item.Get("input").Str != ""
	default:
		return itemType != ""
	}
}

func responsesContentPartsHaveContent(parts gjson.Result) bool {
	if !parts.IsArray() {
		return false
	}
	found := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if responsesContentPartHasContent(part) {
			found = true
			return false
		}
		return true
	})
	return found
}

func responsesContentPartHasContent(part gjson.Result) bool {
	if part.Type == gjson.String {
		return strings.TrimSpace(part.Str) != ""
	}
	if !part.IsObject() {
		return false
	}
	switch partType := part.Get("type").Str; partType {
	case "output_text", "input_text", "text", "summary_text", "reasoning_text":
		return strings.TrimSpace(part.Get("text").Str) != ""
	case "refusal":
		return strings.TrimSpace(part.Get("refusal").Str) != "" || strings.TrimSpace(part.Get("text").Str) != ""
	case "":
		return strings.TrimSpace(part.Get("text").Str) != "" || strings.TrimSpace(part.Get("refusal").Str) != ""
	default:
		return true
	}
}

type responsesStreamEventInfo struct {
	kind      string
	hasUsage  bool
	needPatch bool
	usage     responsesStreamUsage
}

// 改写前的错误、用量和类型共享解码结果；即使事件失败，也保留其中已报告的用量。
func inspectResponsesStreamEvent(event string, enableLog bool) (info responsesStreamEventInfo, firstErr error) {
	typed := false
	for _, payload := range responsesDataLines(event) {
		// 高频文本/推理/工具参数 delta 不含 error/response/转义键时走 gjson 零反射路径。
		if !strings.Contains(payload, `"error"`) && !strings.Contains(payload, `"response"`) && !strings.Contains(payload, `\u`) {
			trimmed := strings.TrimLeft(payload, " \t\r\n")
			if len(trimmed) > 0 && trimmed[0] == '{' && gjson.Valid(payload) {
				typeRes := gjson.Get(payload, "type")
				kind := ""
				if typeRes.Type == gjson.String {
					kind = typeRes.Str
				}
				if kind != "error" && kind != "response.failed" && !isResponsesTerminalType(kind) {
					if !typed && (typeRes.Type == gjson.String || !typeRes.Exists() || typeRes.Type == gjson.Null) {
						info.kind, typed = kind, true
					}
					continue
				}
			}
		}
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &data); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("解析 Responses SSE 数据失败: %w", err)
			}
			continue
		}
		if data == nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("上游 Responses SSE 数据不是 JSON 对象")
			}
			continue
		}
		kind, isString := data["type"].(string)
		if !typed && (isString || data["type"] == nil) {
			info.kind, typed = kind, true
		}
		if !info.hasUsage {
			info.hasUsage, info.needPatch, info.usage = responsesEventUsage(data, kind, enableLog)
		}
		if firstErr != nil {
			continue
		}
		failed := kind == "response.failed" || kind == "error" || data["error"] != nil
		if response, ok := data["response"].(map[string]interface{}); ok && response["status"] == "failed" {
			failed = true
		}
		if !failed {
			continue
		}
		if proxycore.IsUpstreamModelCapacityError([]byte(payload)) {
			firstErr = proxycore.NewRetrySameCandidateError(ErrEmptyStreamResponse)
		} else {
			firstErr = fmt.Errorf("upstream stream failed: %s", utils.TruncateErrorPayload(payload))
		}
	}
	return info, firstErr
}

func (u responsesStreamUsage) snapshot(estimated bool) *types.Usage {
	usage := u.MetricsUsage()
	usage.Estimated = estimated
	return &usage
}

// responsesStreamUsage 在协议用量外保留缓存来源，供客户端补全判断使用。
type responsesStreamUsage struct {
	types.ResponsesUsage
	HasClaudeCache bool
}

type responsesStreamToolArgumentFragment struct {
	key      string
	fragment string
	name     string
	snapshot bool
	rawInput bool
}

func responsesToolFragments(lineIndex int, data map[string]any) ([]responsesStreamToolArgumentFragment, error) {
	var toolArguments []responsesStreamToolArgumentFragment
	eventType, _ := data["type"].(string)
	delta, _ := data["delta"].(string)
	switch eventType {
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if delta != "" {
			toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
				key:      responsesStreamToolArgumentKey(data, lineIndex),
				fragment: delta,
				rawInput: eventType == "response.custom_tool_call_input.delta",
			})
		}
	case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
		arguments, _ := data["arguments"].(string)
		if eventType == "response.custom_tool_call_input.done" {
			arguments, _ = data["input"].(string)
		}
		toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
			key: responsesStreamToolArgumentKey(data, lineIndex), fragment: arguments, snapshot: true,
			rawInput: eventType == "response.custom_tool_call_input.done",
		})
	case "response.output_item.added", "response.output_item.done":
		item, _ := codec.MapField(data, "item")
		if err := appendResponsesToolItem(&toolArguments, item, responsesStreamToolArgumentKey(data, lineIndex), eventType == "response.output_item.done"); err != nil {
			return nil, err
		}
	case "response.completed", "response.incomplete":
		response, _ := codec.MapField(data, "response")
		outputs, _ := codec.SliceField(response, "output")
		for index, rawItem := range outputs {
			item, _ := codec.AsMap(rawItem)
			key := fmt.Sprintf("responses.tool.%d", index)
			if err := appendResponsesToolItem(&toolArguments, item, key, true); err != nil {
				return nil, err
			}
		}
	}
	return toolArguments, nil
}

func appendResponsesToolItem(out *[]responsesStreamToolArgumentFragment, item map[string]any, key string, snapshot bool) error {
	fragment := responsesStreamToolArgumentFragment{key: key}
	fragment.name, _ = codec.StringField(item, "name")
	switch item["type"] {
	case "function_call":
		fragment.fragment, _ = codec.StringField(item, "arguments")
	case "custom_tool_call":
		fragment.fragment, _ = codec.StringField(item, "input")
		fragment.rawInput = true
	case "tool_search_call":
		if fragment.name == "" {
			fragment.name = "tool_search"
		}
		var err error
		fragment.fragment, err = responsesToolSearchArguments(item)
		if err != nil {
			return err
		}
	default:
		return nil
	}
	fragment.snapshot = snapshot || fragment.fragment != ""
	*out = append(*out, fragment)
	return nil
}

func responsesToolSearchArguments(item map[string]interface{}) (string, error) {
	// 同时校验两个业务字段，不能因 arguments 存在而漏过 input。
	values := make(map[string]interface{}, 2)
	for _, field := range []string{"arguments", "input"} {
		if value, exists := item[field]; exists {
			values[field] = value
		}
	}
	if len(values) == 0 {
		return "", nil // added 事件可能尚未携带参数。
	}
	body, err := codec.MarshalJSONNoEscape(values)
	if err != nil {
		return "", fmt.Errorf("编码 Responses 工具搜索参数失败: %w", err)
	}
	return string(body), nil
}

func responsesStreamToolArgumentKey(data map[string]interface{}, fallback int) string {
	for _, field := range []string{"output_index", "item_id", "call_id"} {
		if value, exists := data[field]; exists {
			if key := strings.TrimSpace(fmt.Sprint(value)); key != "" {
				return "responses.tool." + key
			}
		}
	}
	return fmt.Sprintf("responses.tool.default.%d", fallback)
}

func isResponsesTerminalType(kind string) bool {
	return kind == "response.completed" || kind == "response.incomplete"
}

func responsesEventType(event string) string {
	for _, payload := range responsesDataLines(event) {
		if !gjson.Valid(payload) {
			continue
		}
		if t := gjson.Get(payload, "type"); t.Type == gjson.String {
			return t.Str
		}
		return ""
	}
	return ""
}

func extractResponsesStreamResponseID(event string) string {
	for _, jsonStr := range responsesDataLines(event) {
		if !gjson.Valid(jsonStr) {
			continue
		}
		root := gjson.Parse(jsonStr)
		if !root.IsObject() {
			continue
		}
		switch root.Get("type").Str {
		case "response.created", "response.in_progress", "response.incomplete", "response.completed":
		default:
			continue
		}
		if id := root.Get("response.id"); id.Type == gjson.String {
			if responseID := strings.TrimSpace(id.Str); responseID != "" {
				return responseID
			}
		}
		// 少数兼容上游把 response id 放在生命周期事件顶层。只对
		// response.created/in_progress/completed 读取，绝不把 output item
		// 的 id 误当成 response id。
		if id := root.Get("id"); id.Type == gjson.String {
			if responseID := strings.TrimSpace(id.Str); responseID != "" {
				return responseID
			}
		}
	}

	return ""
}

func clearResponsesPreviousIDsFromCompletedEvent(event string) string {
	rewritten, _ := codec.RewriteSSEDataLines(event, func(payload string) (string, bool) {
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &data); err != nil {
			return "", false
		}
		if data["type"] != "response.completed" {
			return "", false
		}
		response, _ := codec.MapField(data, "response")
		changed := false
		for _, target := range [...]map[string]any{data, response} {
			for _, key := range [...]string{"previous_id", "previous_response_id"} {
				if _, exists := target[key]; exists {
					delete(target, key)
					changed = true
				}
			}
		}
		if !changed {
			return "", false
		}
		patched, err := json.Marshal(data)
		if err != nil {
			return "", false
		}
		return string(patched), true
	})
	return rewritten
}
