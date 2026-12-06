// 工具结果在协议间转换时的文本编码与图片提取。
package converters

import (
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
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

// SplitToolResultForChat 拆分带图片的工具结果。Chat 的 tool 消息只能放文本，所以文本留在 tool 消息里，
// 图片放进紧随其后的 user 消息（首项是说明文字，标明图片属于哪次工具调用）。没有图片时 images 为空，文本沿用原编码。
func SplitToolResultForChat(callID string, content interface{}, isError bool) (text string, images []map[string]interface{}, err error) {
	blocks := visionmedia.NormalizeContentBlocks(content)
	if _, isString := content.(string); isString || !blocksContainImage(blocks) {
		return EncodeToolResultText(content, isError), nil, nil
	}
	var texts []string
	for _, block := range blocks {
		typ, _ := block["type"].(string)
		if isImageBlockType(typ) {
			image, ok := visionmedia.ToOpenAIImageContentBlock(block)
			if !ok {
				return "", nil, contract.Invalid("工具结果中的图片缺少有效图片数据或 URL")
			}
			images = append(images, image)
			continue
		}
		blockText, ok := visionmedia.ExtractTextFromBlock(block)
		if !ok {
			return "", nil, contract.Unsupported("转换到 Chat 不支持工具结果内容块 %q", typ)
		}
		texts = append(texts, blockText)
	}
	texts = append(texts, fmt.Sprintf("[该工具返回了 %d 张图片，见紧随其后的用户消息]", len(images)))
	label := map[string]interface{}{"type": "text", "text": fmt.Sprintf("工具调用 %s 返回的图片：", callID)}
	return EncodeToolResultText(strings.Join(texts, "\n"), isError), append([]map[string]interface{}{label}, images...), nil
}

func blocksContainImage(blocks []map[string]interface{}) bool {
	for _, block := range blocks {
		if typ, _ := block["type"].(string); isImageBlockType(typ) {
			return true
		}
	}
	return false
}
