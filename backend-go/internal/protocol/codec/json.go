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

// compactContentRules 按 content 项类型列出日志中保留的字段及截断方式。
var compactContentRules = func() map[string][]compactFieldRule {
	textRules := []compactFieldRule{{"text", truncString(200)}}
	return map[string][]compactFieldRule{
		"text":        textRules,
		"input_text":  textRules,
		"output_text": textRules,
		"tool_use":    {{"id", keepString}, {"name", keepString}, {"input", truncInput(200)}},
		"tool_result": {{"tool_use_id", keepString}, {"content", truncString(200)}, {"is_error", keepBool}},
		"image":       {{"source", imageSourceType}},
		// Codex Responses 特殊项
		"reasoning":            {{"summary", keepAny}, {"encrypted_content", truncString(100)}, {"content", keepAny}},
		"function_call":        {{"call_id", keepString}, {"name", keepString}, {"arguments", truncString(200)}},
		"function_call_output": {{"call_id", keepString}, {"output", truncString(200)}},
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
				for _, rule := range compactContentRules[contentType] {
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
	result := formatJSONWithCompactArrays(truncated, "", 0)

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

// formatMapAsOneLine 将map格式化为单行JSON
func formatMapAsOneLine(m map[string]interface{}) string {
	if len(m) == 0 {
		return "{}"
	}

	var pairs []string
	// 按照特定顺序输出字段（type优先，然后其他字段）
	if typeVal, ok := m["type"]; ok {
		typeJSON := MustMarshal(typeVal)
		pairs = append(pairs, `"type": `+string(typeJSON))
	}

	// 其他字段按字母顺序
	for _, k := range sortedKeys(m) {
		if k == "type" {
			continue // 已经处理过
		}
		v := m[k]
		keyJSON := MustMarshal(k)

		// 对于input字段，使用紧凑的单行显示
		if k == "input" {
			if inputMap, ok := v.(map[string]interface{}); ok {
				valueStr := formatInputMapCompact(inputMap)
				pairs = append(pairs, string(keyJSON)+": "+valueStr)
				continue
			}
		}

		// 对于长字符串字段（如 encrypted_content, arguments, output），进行截断
		if k == "encrypted_content" || k == "arguments" || k == "output" || k == "text" {
			if strVal, ok := v.(string); ok {
				maxLen := 100
				if k == "arguments" || k == "output" || k == "text" {
					maxLen = 200
				}
				if truncated := utils.TruncateRunes(strVal, maxLen); truncated != strVal {
					valueJSON := MustMarshal(truncated)
					pairs = append(pairs, string(keyJSON)+": "+string(valueJSON))
					continue
				}
			}
		}

		valueJSON := MustMarshal(v)
		pairs = append(pairs, string(keyJSON)+": "+string(valueJSON))
	}

	return "{" + strings.Join(pairs, ", ") + "}"
}

// formatInputMapCompact 将input map紧凑格式化为单行
func formatInputMapCompact(m map[string]interface{}) string {
	if len(m) == 0 {
		return "{}"
	}

	var pairs []string
	for _, k := range sortedKeys(m) {
		keyJSON := MustMarshal(k)
		valueJSON := MustMarshal(m[k])
		pairs = append(pairs, string(keyJSON)+": "+string(valueJSON))
	}

	return "{" + strings.Join(pairs, ", ") + "}"
}

// formatMessageAsOneLine 将message对象（包含role和content/parts）格式化为紧凑的一行
// 支持Claude格式：{role: "user", content: [...]}
// 支持Gemini格式：{role: "user", parts: [...]}
func formatMessageAsOneLine(m map[string]interface{}) string {
	var parts []string

	// 先输出role
	if role, ok := m["role"]; ok {
		roleJSON := MustMarshal(role)
		parts = append(parts, `"role": `+string(roleJSON))
	}

	// 处理content字段（Claude格式）
	if content, ok := m["content"]; ok {
		// 如果content是字符串，直接输出
		if contentStr, isString := content.(string); isString {
			contentJSON := MustMarshal(contentStr)
			parts = append(parts, `"content": `+string(contentJSON))
		} else if contentArray, isArray := content.([]interface{}); isArray {
			// content数组已经是紧凑格式，直接格式化
			contentItems := make([]string, len(contentArray))
			for i, item := range contentArray {
				if itemMap, ok := item.(map[string]interface{}); ok {
					contentItems[i] = formatMapAsOneLine(itemMap)
				} else {
					itemJSON := MustMarshal(item)
					contentItems[i] = string(itemJSON)
				}
			}
			parts = append(parts, `"content": [`+strings.Join(contentItems, ", ")+`]`)
		}
	}

	// 处理parts字段（Gemini格式）
	if partsField, ok := m["parts"]; ok {
		if partsArray, isArray := partsField.([]interface{}); isArray {
			partsItems := make([]string, len(partsArray))
			for i, item := range partsArray {
				if itemMap, ok := item.(map[string]interface{}); ok {
					partsItems[i] = formatMapAsOneLine(itemMap)
				} else {
					itemJSON := MustMarshal(item)
					partsItems[i] = string(itemJSON)
				}
			}
			parts = append(parts, `"parts": [`+strings.Join(partsItems, ", ")+`]`)
		}
	}

	return "{" + strings.Join(parts, ", ") + "}"
}

// codexItemTypes 是 Codex Responses input 数组中的特殊项类型。
var codexItemTypes = map[string]bool{"reasoning": true, "function_call": true, "function_call_output": true}

// compactItemTypes 是日志中压缩为单行的项类型：content 项加 Codex 特殊项。
var compactItemTypes = map[string]bool{
	"text": true, "tool_use": true, "tool_result": true, "image": true,
	"input_text": true, "output_text": true,
	"reasoning": true, "function_call": true, "function_call_output": true,
}

// joinCompactItems 把已单行化的数组项按缩进逐行拼接。
func joinCompactItems(items []string, indent string) string {
	return "[\n" + indent + "  " + strings.Join(items, ",\n"+indent+"  ") + "\n" + indent + "]"
}

// formatJSONWithCompactArrays 自定义JSON格式化,对content数组使用紧凑单行显示
func formatJSONWithCompactArrays(data interface{}, indent string, depth int) string {
	switch v := data.(type) {
	case nil:
		return "null"

	case bool:
		if v {
			return "true"
		}
		return "false"

	case float64:
		bytes := MustMarshal(v)
		return string(bytes)

	case string:
		bytes := MustMarshal(v)
		return string(bytes)

	case []interface{}:
		if len(v) == 0 {
			return "[]"
		}

		// 按首元素判断数组类型：content 项 / Codex 特殊项优先，其次是带 role 的 input 数组。
		isCompactContent, isInputArray, isToolsArray := false, false, false
		if firstItem, ok := v[0].(map[string]interface{}); ok {
			typeVal, _ := firstItem["type"].(string)
			_, hasRole := firstItem["role"]
			isCompactContent = compactItemTypes[typeVal]
			isInputArray = hasRole
		} else if _, ok := v[0].(string); ok {
			// 元素全是字符串时视为已简化为工具名的 tools 数组
			isToolsArray = true
			for _, item := range v {
				if _, ok := item.(string); !ok {
					isToolsArray = false
					break
				}
			}
		}

		if isCompactContent {
			items := make([]string, len(v))
			for i, item := range v {
				if itemMap, ok := item.(map[string]interface{}); ok {
					items[i] = formatMapAsOneLine(itemMap)
				} else {
					items[i] = formatJSONWithCompactArrays(item, "", depth+1)
				}
			}
			return joinCompactItems(items, indent)
		}

		if isInputArray {
			items := make([]string, len(v))
			for i, item := range v {
				itemMap, _ := item.(map[string]interface{})
				_, hasRole := itemMap["role"]
				typeVal, _ := itemMap["type"].(string)
				switch {
				case hasRole:
					items[i] = formatMessageAsOneLine(itemMap)
				case codexItemTypes[typeVal]:
					items[i] = formatMapAsOneLine(itemMap)
				default:
					items[i] = formatJSONWithCompactArrays(item, "", depth+1)
				}
			}
			return joinCompactItems(items, indent)
		}

		if isToolsArray {
			// tools数组使用紧凑的单行显示
			items := make([]string, len(v))
			for i, item := range v {
				itemJSON := MustMarshal(item)
				items[i] = string(itemJSON)
			}
			// 始终使用单行显示所有工具
			return "[" + strings.Join(items, ", ") + "]"
		}

		// 普通数组的多行显示
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = indent + "  " + formatJSONWithCompactArrays(item, indent+"  ", depth+1)
		}
		return "[\n" + strings.Join(items, ",\n") + "\n" + indent + "]"

	case map[string]interface{}:
		if len(v) == 0 {
			return "{}"
		}

		// 检查是否是message对象（包含role和content字段）
		if _, hasRole := v["role"]; hasRole {
			if _, hasContent := v["content"]; hasContent {
				// 这是一个message对象，使用紧凑的单行显示
				return formatMessageAsOneLine(v)
			}
		}

		// content 项和 Codex 特殊项使用紧凑的单行显示
		if typeVal, _ := v["type"].(string); compactItemTypes[typeVal] {
			return formatMapAsOneLine(v)
		}

		// 对于普通map,使用多行显示
		keys := sortedKeys(v)
		items := make([]string, len(keys))
		for i, k := range keys {
			value := formatJSONWithCompactArrays(v[k], indent+"  ", depth+1)
			keyJSON := MustMarshal(k)
			items[i] = indent + "  " + string(keyJSON) + ": " + value
		}
		return "{\n" + strings.Join(items, ",\n") + "\n" + indent + "}"

	default:
		bytes := MustMarshal(v)
		return string(bytes)
	}
}

// FormatJSONBytesForLog 格式化JSON字节数组用于日志输出
func FormatJSONBytesForLog(jsonData []byte, maxTextLength int) string {
	jsonData = []byte(RedactSensitivePlaceholdersForLog(string(jsonData)))
	var data interface{}
	if err := json.Unmarshal(jsonData, &data); err != nil {
		// 如果不是有效JSON,按字符串处理
		return utils.TruncateRunes(string(jsonData), 500)
	}

	return FormatJSONForLog(data, maxTextLength)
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

// FormatJSONBytesRaw 原始输出JSON字节数组（不缩进、不截断、不重排序）
func FormatJSONBytesRaw(jsonData []byte) string {
	return RedactSensitivePlaceholdersForLog(string(jsonData))
}

// RedactSensitivePlaceholdersForLog 去掉请求级占位符中的随机映射 ID，日志只保留类型。
// 仅覆盖新格式的完整语义占位符。
func RedactSensitivePlaceholdersForLog(text string) string {
	return semanticPlaceholderPattern.ReplaceAllString(text, `MASKED_${1}_REDACTED`)
}
