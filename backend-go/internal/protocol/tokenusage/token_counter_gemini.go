package tokenusage

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

// EstimateGeminiRequestTokens 从 Gemini 原生请求体估算输入 token。
// 支持直接输入和 generateContentRequest 包装；请求格式错误时显式返回错误。
// inlineData、fileData 走定额，工具参数和返回值按 JSON 内容计数。
func EstimateGeminiRequestTokens(bodyBytes []byte) (int, error) {
	var envelope *struct {
		GenerateContentRequest json.RawMessage `json:"generateContentRequest"`
	}
	if err := json.Unmarshal(bodyBytes, &envelope); err != nil {
		return 0, fmt.Errorf("解析 Gemini 计数请求失败: %w", err)
	}
	if envelope == nil {
		return 0, fmt.Errorf("Gemini 计数请求必须是 JSON 对象")
	}
	// 与原生接口一致：包装请求存在时使用其中的输入，不重复统计顶层 contents。
	if len(envelope.GenerateContentRequest) > 0 {
		bodyBytes = envelope.GenerateContentRequest
	}

	// 用现有协议类型验证已知字段，但估算保留原始 JSON，避免工具 Schema 清洗
	// 或协议类型未声明的新字段改变计数内容。
	var validated *types.GeminiRequest
	if err := json.Unmarshal(bodyBytes, &validated); err != nil {
		return 0, fmt.Errorf("Gemini 计数请求字段格式错误: %w", err)
	}
	if validated == nil {
		return 0, fmt.Errorf("Gemini 计数输入必须是 JSON 对象")
	}
	if validated.Contents == nil && validated.SystemInstruction == nil && validated.Tools == nil {
		return 0, fmt.Errorf("Gemini 计数请求必须包含 contents、systemInstruction 或 tools")
	}

	root := gjson.ParseBytes(bodyBytes)
	var systemRes, contentsRes, toolsRes gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "systemInstruction":
			systemRes = value
		case "contents":
			contentsRes = value
		case "tools":
			toolsRes = value
		}
		return true
	})

	total := 0

	if systemRes.Exists() && systemRes.Type != gjson.Null {
		tokens, err := estimateGeminiContentTokensGJSON(systemRes)
		if err != nil {
			return 0, fmt.Errorf("systemInstruction 格式错误: %w", err)
		}
		total += tokens
	}

	if contentsRes.IsArray() {
		var contentErr error
		idx := 0
		contentsRes.ForEach(func(_, content gjson.Result) bool {
			tokens, err := estimateGeminiContentTokensGJSON(content)
			if err != nil {
				contentErr = fmt.Errorf("contents[%d] 格式错误: %w", idx, err)
				return false
			}
			total += 4 + tokens
			idx++
			return true
		})
		if contentErr != nil {
			return 0, contentErr
		}
	}

	if toolsRes.IsArray() {
		var toolErr error
		toolIdx := 0
		declarations := 0
		toolsRes.ForEach(func(_, tool gjson.Result) bool {
			if !tool.IsObject() {
				toolErr = fmt.Errorf("tools[%d] 必须是非空 JSON 对象", toolIdx)
				return false
			}
			hasField := false
			tool.ForEach(func(key, value gjson.Result) bool {
				hasField = true
				if key.Str == "functionDeclarations" && value.IsArray() {
					value.ForEach(func(_, _ gjson.Result) bool {
						declarations++
						return true
					})
				}
				return true
			})
			if !hasField {
				toolErr = fmt.Errorf("tools[%d] 必须是非空 JSON 对象", toolIdx)
				return false
			}
			toolIdx++
			return true
		})
		if toolErr != nil {
			return 0, toolErr
		}
		if declarations == 0 {
			declarations = toolIdx
		}
		estimated := EstimateTokens(toolsRes.Raw)
		if minimum := declarations * 150; estimated < minimum {
			estimated = minimum
		}
		total += estimated
	}

	return total, nil
}

// estimateGeminiContentTokensGJSON 保留媒体定额，仅将函数参数和返回值按完整 JSON 计数。
// 通用 estimateGJSONValue 会忽略数字、布尔值及对象字段名，不适合这些工具数据。
func estimateGeminiContentTokensGJSON(content gjson.Result) (int, error) {
	if !content.IsObject() {
		return 0, fmt.Errorf("内容必须是 JSON 对象")
	}
	var contentStack [8]gjsonField
	contentFields := collectGJSONFields(content, contentStack[:0])
	parts, hasParts := findGJSONField(contentFields, "parts")
	if !hasParts || !parts.IsArray() {
		return 0, fmt.Errorf("parts 必须是非空数组")
	}
	total, _ := estimateGJSONObjectFields(contentFields, "parts", "")

	partCount := 0
	var partErr error
	parts.ForEach(func(_, part gjson.Result) bool {
		idx := partCount
		partCount++
		if !part.IsObject() {
			partErr = fmt.Errorf("parts[%d] 必须是非空 JSON 对象", idx)
			return false
		}
		var partStack [8]gjsonField
		partFields := collectGJSONFields(part, partStack[:0])
		if len(partFields) == 0 {
			partErr = fmt.Errorf("parts[%d] 必须是非空 JSON 对象", idx)
			return false
		}

		// 保留 part 包装，让通用估算识别 inlineData/fileData 的媒体定额。
		// 函数数据在后续按完整 JSON 单独计数，先从这一分支排除，避免重复且零 map 拷贝。
		tokens, _ := estimateGJSONObjectEntries(partFields, "functionCall", "functionResponse")
		total += tokens

		for _, field := range [2]struct {
			name    string
			payload string
		}{
			{"functionCall", "args"},
			{"functionResponse", "response"},
		} {
			fnVal, exists := findGJSONField(partFields, field.name)
			if !exists {
				continue
			}
			if !fnVal.IsObject() {
				partErr = fmt.Errorf("parts[%d].%s 必须是 JSON 对象", idx, field.name)
				return false
			}
			var fnStack [8]gjsonField
			fnFields := collectGJSONFields(fnVal, fnStack[:0])
			nameVal, hasName := findGJSONField(fnFields, "name")
			if !hasName || nameVal.Type != gjson.String || strings.TrimSpace(nameVal.Str) == "" {
				partErr = fmt.Errorf("parts[%d].%s.name 必须是非空字符串", idx, field.name)
				return false
			}
			fnTokens, _ := estimateGJSONObjectFields(fnFields, field.payload, "")
			total += fnTokens
			if payloadVal, hasPayload := findGJSONField(fnFields, field.payload); hasPayload {
				if !payloadVal.IsObject() {
					partErr = fmt.Errorf("parts[%d].%s.%s 必须是 JSON 对象", idx, field.name, field.payload)
					return false
				}
				total += EstimateTokens(payloadVal.Raw)
			}
		}
		return true
	})
	if partErr != nil {
		return 0, partErr
	}
	if partCount == 0 {
		return 0, fmt.Errorf("parts 必须是非空数组")
	}
	return total, nil
}
