package tokenusage

import (
	"bytes"
	"encoding/json"
	"unicode"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	// estimatedImageTokens 是未知尺寸图片/音视频的保守视觉定额。
	// 对齐 Claude 对约 1024² 图的量级，避免把 base64 字符长度当成文本 token。
	estimatedImageTokens = 1600

	// estimatedFileTokens 是 PDF/文件附件的固定定额。
	// 真实页数与解析成本只有上游知道；本地只给一个不会触发 200K 压缩的占位值。
	estimatedFileTokens = 4096
)

// EstimateTokens 估算文本的 token 数量
// 使用字符估算法：
// - 中文/日文/韩文：约 1.5 字符/token
// - 英文及其他：约 3.5 字符/token
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}

	var cjk, other int
	for i := 0; i < len(text); {
		b := text[i]
		if b < utf8.RuneSelf {
			if b != ' ' && (b < '\t' || b > '\r') {
				other++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if isCJK(r) {
			cjk++
		} else if !unicode.IsSpace(r) {
			other++
		}
		i += size
	}
	return int(float64(cjk)/1.5 + float64(other)/3.5 + 0.5)
}

func estimateBytesTokens(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	var cjk, other int
	for i := 0; i < len(data); {
		b := data[i]
		if b < utf8.RuneSelf {
			if b != ' ' && (b < '\t' || b > '\r') {
				other++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if isCJK(r) {
			cjk++
		} else if !unicode.IsSpace(r) {
			other++
		}
		i += size
	}
	return int(float64(cjk)/1.5 + float64(other)/3.5 + 0.5)
}

// EstimateRequestTokens 从请求体估算输入 token。
// 只统计文本和工具定义；图片/PDF/文件走定额，不把 base64 当成长文本。
func EstimateRequestTokens(bodyBytes []byte) int {
	tokens, _ := analyzeRequest(bodyBytes, false)
	return tokens
}

// AnalyzeRequestTokens 一次扫描同时返回 Messages/Chat 请求的估算输入 token 与不透明媒体标记。
func AnalyzeRequestTokens(bodyBytes []byte) (int, bool) {
	return analyzeRequest(bodyBytes, false)
}

// EstimateResponsesRequestTokens 从 Responses API 请求体估算输入 token。
// 支持 instructions、input (string 或 []item) 格式；媒体块同样走定额。
func EstimateResponsesRequestTokens(bodyBytes []byte) int {
	tokens, _ := analyzeRequest(bodyBytes, true)
	return tokens
}

// AnalyzeResponsesRequestTokens 一次扫描同时返回 Responses 请求的估算输入 token 与不透明媒体标记。
func AnalyzeResponsesRequestTokens(bodyBytes []byte) (int, bool) {
	return analyzeRequest(bodyBytes, true)
}

// RequestContainsOpaqueMedia 判断请求是否含图片、PDF、文件等不透明媒体。
// 这类内容的真实 token 只能由上游计量，本地估算不得覆盖客户端 usage。
func RequestContainsOpaqueMedia(bodyBytes []byte) bool {
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	if trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return isDataURLBytes(bodyBytes)
	}
	root := gjson.ParseBytes(trimmed)
	var systemRes, messagesRes, instructionsRes, inputRes gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "system":
			systemRes = value
		case "messages":
			messagesRes = value
		case "instructions":
			instructionsRes = value
		case "input":
			inputRes = value
		}
		return true
	})
	if gjsonValueContainsOpaque(systemRes) || gjsonValueContainsOpaque(messagesRes) {
		return true
	}
	if instructionsRes.Type == gjson.String && isDataURL(instructionsRes.Str) {
		return true
	}
	return gjsonResponsesInputContainsOpaque(inputRes)
}

func analyzeRequest(bodyBytes []byte, responses bool) (int, bool) {
	if len(bodyBytes) == 0 {
		return 0, false
	}
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 {
		return 0, false
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	if trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return estimateBytesString(bodyBytes)
	}

	root := gjson.ParseBytes(trimmed)
	var systemRes, messagesRes, instructionsRes, inputRes, toolsRes gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "system":
			systemRes = value
		case "messages":
			messagesRes = value
		case "instructions":
			instructionsRes = value
		case "input":
			inputRes = value
		case "tools":
			toolsRes = value
		}
		return true
	})

	var total, tokens int
	var opaque, hasMedia bool
	if responses {
		if instructionsRes.Type == gjson.String {
			total, opaque = estimateString(instructionsRes.Str)
		}
		tokens, hasMedia = estimateGJSONResponsesInputTokens(inputRes)
	} else {
		total, opaque = estimateGJSONValue(systemRes)
		tokens, hasMedia = estimateGJSONMessagesTokens(messagesRes)
	}
	total += tokens
	opaque = opaque || hasMedia

	if toolsRes.IsArray() {
		count := 0
		toolsRes.ForEach(func(_, _ gjson.Result) bool {
			count++
			return true
		})
		cost := count * 150
		if responses {
			if rawTokens := EstimateTokens(toolsRes.Raw); rawTokens > cost {
				cost = rawTokens
			}
		}
		total += cost
	}
	return total, opaque
}

func estimateJSONTokens(value interface{}) int {
	if value == nil {
		return 0
	}
	data, err := json.Marshal(value)
	if err != nil {
		return 0
	}
	return estimateBytesTokens(data)
}

// EstimateResponseTokens 从响应内容估算输出 token
func EstimateResponseTokens(content interface{}) int {
	if content == nil {
		return 0
	}

	// 字符串内容
	if str, ok := content.(string); ok {
		return EstimateTokens(str)
	}

	// 内容数组
	if arr, ok := content.([]interface{}); ok {
		total := 0
		for _, item := range arr {
			if m, ok := item.(map[string]interface{}); ok {
				if text, ok := m["text"].(string); ok {
					total += EstimateTokens(text)
				}
				// tool_use 的 input 也计入
				if input, ok := m["input"]; ok {
					data := codec.MustMarshal(input)
					total += estimateBytesTokens(data)
				}
			}
		}
		return total
	}

	return estimateJSONTokens(content)
}

// isCJK 判断是否为中日韩字符
func isCJK(r rune) bool {
	if r < 0x1100 {
		return false
	}
	if r >= 0x4E00 && r <= 0x9FFF {
		return true
	}
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}
