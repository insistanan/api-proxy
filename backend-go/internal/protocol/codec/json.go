package codec

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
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

// MarshalJSONIndentNoEscape 以指定缩进序列化 JSON 并禁用 HTML 转义，保留末尾换行符（适用于配置文件写出）。
func MarshalJSONIndentNoEscape(v interface{}, prefix, indent string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent(prefix, indent)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MaskSensitiveHeaderValue 脱敏单个敏感请求头的值。
func MaskSensitiveHeaderValue(key, value string) string {
	switch {
	case len(key) == len("authorization") && strings.EqualFold(key, "authorization"):
		if strings.HasPrefix(value, "Bearer ") {
			return "Bearer " + MaskAPIKey(value[7:])
		}
		return MaskAPIKey(value)
	case (len(key) == len("x-api-key") && strings.EqualFold(key, "x-api-key")) ||
		(len(key) == len("x-goog-api-key") && strings.EqualFold(key, "x-goog-api-key")):
		return MaskAPIKey(value)
	default:
		return value
	}
}

// MaskSensitiveHeaders 脱敏敏感请求头
func MaskSensitiveHeaders(headers map[string]string) map[string]string {
	masked := make(map[string]string, len(headers))
	for key, value := range headers {
		masked[key] = MaskSensitiveHeaderValue(key, value)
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
