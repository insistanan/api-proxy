// 工具结果在协议间转换时的文本编码与图片提取。
package converters

import (
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// ToolResultText 提取 Claude tool_result 的纯文本内容；非文本块序列化为 JSON。
func ToolResultText(content interface{}) string {
	if content == nil {
		return ""
	}
	if text, ok := content.(string); ok {
		return text
	}
	if blocks := visionmedia.NormalizeContentBlocks(content); len(blocks) > 0 {
		texts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok && text != "" {
				texts = append(texts, text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	if encoded, err := codec.MarshalJSONNoEscape(content); err == nil {
		return string(encoded)
	}
	return ""
}

// EncodeToolResultText 把 Claude 的 is_error 语义编码进纯文本。
// Chat / Responses 没有原生错误标记，用明确前缀让模型感知工具执行失败。
func EncodeToolResultText(content interface{}, isError bool) string {
	text := ToolResultText(content)
	if !isError {
		return text
	}
	if strings.TrimSpace(text) == "" {
		return "Error: tool execution failed"
	}
	return "Error: " + text
}
