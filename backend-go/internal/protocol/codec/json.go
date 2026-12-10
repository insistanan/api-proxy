package codec

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/utils"
)

var semanticPlaceholderPattern = regexp.MustCompile(`\bMASKED_([A-Z0-9_]+)_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)\b`)

// StringValue 读取 JSON 中的可选字符串字段；缺失或类型不符时返回空串。
func StringValue(value interface{}) string {
	text, _ := value.(string)
	return text
}

// MustMarshal 序列化仅由字符串等可编码值组成的数据；编码失败说明调用方传入了不可序列化的类型，属于编程错误，直接 panic。
func MustMarshal(v interface{}) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic("codec.MustMarshal: " + err.Error())
	}
	return data
}

// MustMarshalIndent 与 MustMarshal 约束相同，输出带缩进的 JSON。
func MustMarshalIndent(v interface{}, prefix, indent string) []byte {
	data, err := json.MarshalIndent(v, prefix, indent)
	if err != nil {
		panic("codec.MustMarshalIndent: " + err.Error())
	}
	return data
}

// MarshalJSONNoEscape 序列化 JSON 并禁用 HTML 字符转义
// 使用 json.Encoder + SetEscapeHTML(false) 避免将 <, >, & 等字符转义为 \u003c 等
// 返回去除末尾换行符的字节数组
func MarshalJSONNoEscape(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	// json.Encoder.Encode 会在末尾添加换行符，需要去掉
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// TruncateJSONIntelligently 智能截断JSON中的长文本内容,保持结构完整
// 只截断字符串值,不影响JSON结构
func TruncateJSONIntelligently(data interface{}, maxTextLength int) interface{} {
	if data == nil {
		return nil
	}

	switch v := data.(type) {
	case string:
		return utils.TruncateRunes(v, maxTextLength)

	case float64, int, int64, bool:
		return v

	case []interface{}:
		result := make([]interface{}, len(v))
		for i, item := range v {
			result[i] = TruncateJSONIntelligently(item, maxTextLength)
		}
		return result

	case map[string]interface{}:
		result := make(map[string]interface{}, len(v))
		for key, value := range v {
			result[key] = TruncateJSONIntelligently(value, maxTextLength)
		}
		return result

	default:
		return v
	}
}

// SimplifyToolsArray 简化tools数组为名称列表,减少日志输出
// 将完整的工具定义简化为只显示工具名称
func SimplifyToolsArray(data interface{}) interface{} {
	if data == nil {
		return nil
	}

	switch v := data.(type) {
	case []interface{}:
		result := make([]interface{}, len(v))
		for i, item := range v {
			result[i] = SimplifyToolsArray(item)
		}
		return result

	case map[string]interface{}:
		result := make(map[string]interface{}, len(v))
		for key, value := range v {
			// 如果是tools字段且是数组,提取工具名称
			if key == "tools" {
				if toolsArray, ok := value.([]interface{}); ok {
					result[key] = extractToolNames(toolsArray)
					continue
				}
			}
			// 如果是content字段且是数组,标记为需要紧凑显示
			if key == "content" {
				if contentArray, ok := value.([]interface{}); ok {
					result[key] = compactContentArray(contentArray)
					continue
				}
			}
			// 如果是contents字段（Gemini格式）且是数组,紧凑显示
			if key == "contents" {
				if contentsArray, ok := value.([]interface{}); ok {
					result[key] = compactGeminiContentsArray(contentsArray)
					continue
				}
			}
			result[key] = SimplifyToolsArray(value)
		}
		return result

	default:
		return v
	}
}

// compactFieldRule 描述 content 项中一个保留字段：pick 返回保留值及是否保留。
type compactFieldRule struct {
	key  string
	pick func(raw interface{}) (interface{}, bool)
}

func keepString(raw interface{}) (interface{}, bool) { s, ok := raw.(string); return s, ok }
func keepBool(raw interface{}) (interface{}, bool)   { b, ok := raw.(bool); return b, ok }
func keepAny(raw interface{}) (interface{}, bool)    { return raw, true }

func truncString(limit int) func(interface{}) (interface{}, bool) {
	return func(raw interface{}) (interface{}, bool) {
		s, ok := raw.(string)
		if !ok {
			return nil, false
		}
		return utils.TruncateRunes(s, limit), true
	}
}

func truncInput(limit int) func(interface{}) (interface{}, bool) {
	return func(raw interface{}) (interface{}, bool) { return truncateInputValues(raw, limit), true }
}

// imageSourceType 只保留 image.source 的 type，丢弃 base64 数据。
func imageSourceType(raw interface{}) (interface{}, bool) {
	source, ok := raw.(map[string]interface{})
	if !ok {
		return nil, false
	}
	return map[string]interface{}{"type": source["type"]}, true
}

type compactContentRule struct {
	fields     []compactFieldRule
	codexInput bool
}

// compactContentRules 同时定义单行显示的类型、保留字段和 Codex 角色数组中的特殊项。
var compactContentRules = func() map[string]compactContentRule {
	textRules := []compactFieldRule{{"text", truncString(200)}}
	return map[string]compactContentRule{
		"text":                 {fields: textRules},
		"input_text":           {fields: textRules},
		"output_text":          {fields: textRules},
		"tool_use":             {fields: []compactFieldRule{{"id", keepString}, {"name", keepString}, {"input", truncInput(200)}}},
		"tool_result":          {fields: []compactFieldRule{{"tool_use_id", keepString}, {"content", truncString(200)}, {"is_error", keepBool}}},
		"image":                {fields: []compactFieldRule{{"source", imageSourceType}}},
		"reasoning":            {fields: []compactFieldRule{{"summary", keepAny}, {"encrypted_content", truncString(100)}, {"content", keepAny}}, codexInput: true},
		"function_call":        {fields: []compactFieldRule{{"call_id", keepString}, {"name", keepString}, {"arguments", truncString(200)}}, codexInput: true},
		"function_call_output": {fields: []compactFieldRule{{"call_id", keepString}, {"output", truncString(200)}}, codexInput: true},
	}
}()

// compactContentArray 紧凑显示content数组
// 只保留type和text/id/name等关键字段的简短摘要
func compactContentArray(contents []interface{}) []interface{} {
	result := make([]interface{}, len(contents))
	for i, item := range contents {
		if contentMap, ok := item.(map[string]interface{}); ok {
			compact := make(map[string]interface{})

			if contentType, ok := contentMap["type"].(string); ok {
				compact["type"] = contentType
				for _, rule := range compactContentRules[contentType].fields {
					raw, present := contentMap[rule.key]
					if !present {
						continue
					}
					if value, keep := rule.pick(raw); keep {
						compact[rule.key] = value
					}
				}
			}
			result[i] = compact
		} else {
			result[i] = item
		}
	}
	return result
}

// compactGeminiContentsArray 紧凑显示Gemini contents数组
// Gemini格式: contents[].{role, parts[].{text, functionCall, functionResponse}}
func compactGeminiContentsArray(contents []interface{}) []interface{} {
	result := make([]interface{}, len(contents))
	for i, item := range contents {
		if contentMap, ok := item.(map[string]interface{}); ok {
			compact := make(map[string]interface{})

			// 保留role字段
			if role, ok := contentMap["role"].(string); ok {
				compact["role"] = role
			}

			// 处理parts数组
			if parts, ok := contentMap["parts"].([]interface{}); ok {
				compactParts := make([]interface{}, len(parts))
				for j, part := range parts {
					if partMap, ok := part.(map[string]interface{}); ok {
						compactPart := compactGeminiPart(partMap)
						compactParts[j] = compactPart
					} else {
						compactParts[j] = part
					}
				}
				compact["parts"] = compactParts
			}

			result[i] = compact
		} else {
			result[i] = item
		}
	}
	return result
}

// compactGeminiPart 紧凑显示单个Gemini part
func compactGeminiPart(partMap map[string]interface{}) map[string]interface{} {
	compact := make(map[string]interface{})

	// 处理text字段
	if text, ok := partMap["text"].(string); ok {
		compact["text"] = utils.TruncateRunes(text, 200)
	}

	// 处理functionCall字段
	if fc, ok := partMap["functionCall"].(map[string]interface{}); ok {
		compactFC := make(map[string]interface{})
		if name, ok := fc["name"].(string); ok {
			compactFC["name"] = name
		}
		// args字段紧凑显示
		if args, ok := fc["args"]; ok {
			compactFC["args"] = truncateInputValues(args, 200)
		}
		compact["functionCall"] = compactFC
	}

	// 处理functionResponse字段
	if fr, ok := partMap["functionResponse"].(map[string]interface{}); ok {
		compactFR := make(map[string]interface{})
		if name, ok := fr["name"].(string); ok {
			compactFR["name"] = name
		}
		// response字段紧凑显示
		if response, ok := fr["response"]; ok {
			compactFR["response"] = truncateInputValues(response, 200)
		}
		compact["functionResponse"] = compactFR
	}

	// 处理inlineData字段（图片等）
	if inlineData, ok := partMap["inlineData"].(map[string]interface{}); ok {
		compactInline := make(map[string]interface{})
		if mimeType, ok := inlineData["mimeType"].(string); ok {
			compactInline["mimeType"] = mimeType
		}
		// data字段只显示前50个字符
		if data, ok := inlineData["data"].(string); ok {
			if len(data) > 50 {
				compactInline["data"] = data[:50] + "...[base64]"
			} else {
				compactInline["data"] = data
			}
		}
		compact["inlineData"] = compactInline
	}

	// 处理fileData字段
	if fileData, ok := partMap["fileData"].(map[string]interface{}); ok {
		compact["fileData"] = fileData
	}

	// 处理thought字段
	if thought, ok := partMap["thought"].(bool); ok && thought {
		compact["thought"] = thought
	}

	return compact
}

// truncateInputValues 递归截断input对象中的长字符串值
// 保留JSON结构,只截断字符串值到指定长度
func truncateInputValues(data interface{}, maxLength int) interface{} {
	switch v := data.(type) {
	case string:
		return utils.TruncateRunes(v, maxLength)

	case map[string]interface{}:
		result := make(map[string]interface{}, len(v))
		for key, value := range v {
			result[key] = truncateInputValues(value, maxLength)
		}
		return result

	case []interface{}:
		result := make([]interface{}, len(v))
		for i, item := range v {
			result[i] = truncateInputValues(item, maxLength)
		}
		return result

	default:
		return v
	}
}

// extractToolNames 从tools数组中提取所有工具名称
// 支持Claude格式、OpenAI格式和Gemini格式
func extractToolNames(toolsArray []interface{}) []interface{} {
	var names []interface{}

	for _, tool := range toolsArray {
		toolMap, ok := tool.(map[string]interface{})
		if !ok {
			// 如果不是 map，可能已经是简化后的名称字符串
			names = append(names, tool)
			continue
		}

		// Gemini格式: tool.functionDeclarations[].name
		if funcDecls, ok := toolMap["functionDeclarations"].([]interface{}); ok {
			for _, funcDecl := range funcDecls {
				if declMap, ok := funcDecl.(map[string]interface{}); ok {
					if name, ok := declMap["name"].(string); ok {
						names = append(names, name)
					}
				}
			}
			continue
		}

		// Claude格式: tool.name
		if name, ok := toolMap["name"].(string); ok {
			names = append(names, name)
			continue
		}

		// OpenAI格式: tool.function.name
		if function, ok := toolMap["function"].(map[string]interface{}); ok {
			if name, ok := function["name"].(string); ok {
				names = append(names, name)
				continue
			}
		}

		// 未知格式，保留原始对象
		names = append(names, tool)
	}

	return names
}

// FormatJSONForLog 格式化JSON用于日志输出
// 先简化tools,再截断长文本,最后美化格式
func FormatJSONForLog(data interface{}, maxTextLength int) string {
	// 先简化tools和content数组
	simplified := SimplifyToolsArray(data)
	// 再截断长文本
	truncated := TruncateJSONIntelligently(simplified, maxTextLength)

	// 使用自定义格式化来实现content数组的紧凑显示
	result := formatJSONWithCompactArrays(truncated, "")

	return RedactSensitivePlaceholdersForLog(result)
}

// sortedKeys 返回按字典序排序的 key，保证日志输出顺序稳定
func sortedKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatJSONField(key, encodedValue string) string {
	return string(MustMarshal(key)) + ": " + encodedValue
}

func formatMapAsOneLine(m map[string]any) string {
	return formatInlineObject(m, "type", func(key string, value any) string {
		if key == "input" {
			if input, ok := value.(map[string]any); ok {
				return formatInlineObject(input, "", marshalLogField)
			}
		}
		if text, ok := value.(string); ok {
			switch key {
			case "encrypted_content":
				value = utils.TruncateRunes(text, 100)
			case "arguments", "output", "text":
				value = utils.TruncateRunes(text, 200)
			}
		}
		return string(MustMarshal(value))
	})
}

func marshalLogField(_ string, value any) string { return string(MustMarshal(value)) }

func formatInlineObject(m map[string]any, first string, encode func(string, any) string) string {
	var inline [8]string
	pairs := inline[:0]
	if first != "" {
		if value, ok := m[first]; ok {
			pairs = append(pairs, formatJSONField(first, encode(first, value)))
		}
	}
	for _, key := range sortedKeys(m) {
		if first == "" || key != first {
			pairs = append(pairs, formatJSONField(key, encode(key, m[key])))
		}
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

// formatMessageAsOneLine 只保留日志中需要单行展示的消息字段。
func formatMessageAsOneLine(m map[string]any) string {
	var fields []string
	if role, ok := m["role"]; ok {
		fields = append(fields, formatJSONField("role", string(MustMarshal(role))))
	}
	for _, key := range []string{"content", "parts"} {
		switch value := m[key].(type) {
		case string:
			if key == "content" {
				fields = append(fields, formatJSONField(key, string(MustMarshal(value))))
			}
		case []any:
			items := make([]string, len(value))
			for i, block := range value {
				if object, ok := block.(map[string]any); ok {
					items[i] = formatMapAsOneLine(object)
				} else {
					items[i] = string(MustMarshal(block))
				}
			}
			fields = append(fields, formatJSONField(key, "["+strings.Join(items, ", ")+"]"))
		}
	}
	return "{" + strings.Join(fields, ", ") + "}"
}

func formatLogArray(values []any, indent string) string {
	if len(values) == 0 {
		return "[]"
	}
	first, _ := values[0].(map[string]any)
	kind, _ := first["type"].(string)
	_, compactContent := compactContentRules[kind]
	_, compactInput := first["role"]
	_, inline := values[0].(string)
	childIndent := indent + "  "
	if compactContent || compactInput {
		childIndent = ""
	}
	items := make([]string, len(values))
	for i, value := range values {
		object, isObject := value.(map[string]any)
		itemType, _ := object["type"].(string)
		_, hasRole := object["role"]
		switch {
		case isObject && compactContent:
			items[i] = formatMapAsOneLine(object)
		case compactInput && hasRole:
			items[i] = formatMessageAsOneLine(object)
		case compactInput && compactContentRules[itemType].codexInput:
			items[i] = formatMapAsOneLine(object)
		default:
			items[i] = formatJSONWithCompactArrays(value, childIndent)
		}
		if inline {
			_, inline = value.(string)
		}
	}
	if inline {
		return "[" + strings.Join(items, ", ") + "]"
	}
	return "[\n" + indent + "  " + strings.Join(items, ",\n"+indent+"  ") + "\n" + indent + "]"
}

func formatJSONWithCompactArrays(data any, indent string) string {
	switch value := data.(type) {
	case []any:
		return formatLogArray(value, indent)
	case map[string]any:
		if len(value) == 0 {
			return "{}"
		}
		if _, hasRole := value["role"]; hasRole {
			if _, hasContent := value["content"]; hasContent {
				return formatMessageAsOneLine(value)
			}
		}
		kind, _ := value["type"].(string)
		if _, compact := compactContentRules[kind]; compact {
			return formatMapAsOneLine(value)
		}
		childIndent := indent + "  "
		keys := sortedKeys(value)
		items := make([]string, len(keys))
		for i, key := range keys {
			items[i] = childIndent + formatJSONField(key, formatJSONWithCompactArrays(value[key], childIndent))
		}
		return "{\n" + strings.Join(items, ",\n") + "\n" + indent + "}"
	default:
		return string(MustMarshal(value))
	}
}

// MaskSensitiveHeaders 脱敏敏感请求头
func MaskSensitiveHeaders(headers map[string]string) map[string]string {
	sensitiveKeys := map[string]bool{
		"authorization":  true,
		"x-api-key":      true,
		"x-goog-api-key": true,
	}

	masked := make(map[string]string, len(headers))
	for key, value := range headers {
		lowerKey := strings.ToLower(key)
		if sensitiveKeys[lowerKey] {
			if lowerKey == "authorization" && strings.HasPrefix(value, "Bearer ") {
				token := value[7:]
				masked[key] = "Bearer " + MaskAPIKey(token)
			} else {
				masked[key] = MaskAPIKey(value)
			}
		} else {
			masked[key] = value
		}
	}
	return masked
}

// MaskAPIKey 掩码API密钥
func MaskAPIKey(key string) string {
	if key == "" {
		return ""
	}

	length := len(key)
	if length <= 10 {
		if length <= 5 {
			return "***"
		}
		return key[:3] + "***" + key[length-2:]
	}

	return key[:8] + "***" + key[length-5:]
}

// RedactSensitivePlaceholdersForLog 去掉请求级占位符中的随机映射 ID，日志只保留类型。
// 仅覆盖新格式的完整语义占位符。
func RedactSensitivePlaceholdersForLog(text string) string {
	if !strings.Contains(text, "MASKED_") {
		return text
	}
	return semanticPlaceholderPattern.ReplaceAllString(text, `MASKED_${1}_REDACTED`)
}
