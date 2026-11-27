package mediasanitizer

import (
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

// UnsupportedImageMarker 是图片被降级为纯文本时的占位提示符。
const UnsupportedImageMarker = "[Unsupported Image]"

// IsUnsupportedImageError 检测上游返回的错误是否属于模型不支持图片/多模态输入（模态拒绝）。
func IsUnsupportedImageError(statusCode int, responseBodyBytes []byte) bool {
	if len(responseBodyBytes) == 0 {
		return false
	}

	if statusCode != 400 && statusCode != 415 && statusCode != 422 && statusCode != 501 {
		return false
	}

	lowerMessage := strings.ToLower(string(responseBodyBytes))

	// 自证性表述：这类短语本身就断言了“仅支持纯文本”，属于模态拒绝
	selfEvidentHints := []string{
		"only support text",
		"only supports text",
		"text only",
		"text-only",
		"model does not accept image",
		"model does not support image",
	}
	for _, hint := range selfEvidentHints {
		if strings.Contains(lowerMessage, hint) {
			return true
		}
	}

	mentionsImage := strings.Contains(lowerMessage, "image") ||
		strings.Contains(lowerMessage, "vision") ||
		strings.Contains(lowerMessage, "multimodal") ||
		strings.Contains(lowerMessage, "multi-modal") ||
		strings.Contains(lowerMessage, "modality") ||
		strings.Contains(lowerMessage, "modalities") ||
		strings.Contains(lowerMessage, "media") ||
		strings.Contains(lowerMessage, "attachment")

	if !mentionsImage {
		return false
	}

	unsupportedHints := []string{
		"unsupported",
		"not supported",
		"does not support",
		"doesn't support",
		"do not support",
		"don't support",
		"invalid content type",
		"invalid message content",
		"unknown variant",
		"unknown content type",
		"unrecognized content type",
		"cannot process",
		"cannot handle",
		"can't process",
		"can't handle",
		"unable to process",
	}

	for _, hint := range unsupportedHints {
		if strings.Contains(lowerMessage, hint) {
			return true
		}
	}

	return false
}

// SanitizeImagesWithMarker 扫描请求体并将各类图片块替换为文本占位符 [Unsupported Image]。
// 支持 Anthropic messages、Responses input、Gemini contents 与 OpenAI image_url 格式。
func SanitizeImagesWithMarker(requestBodyBytes []byte) ([]byte, bool, int) {
	if len(requestBodyBytes) == 0 {
		return requestBodyBytes, false, 0
	}

	payload, ok := codec.DecodeJSONObject(requestBodyBytes)
	if !ok {
		return requestBodyBytes, false, 0
	}

	totalReplaced := sanitizeMessageImages(payload) +
		sanitizeResponsesInputImages(payload) +
		sanitizeGeminiContentImages(payload)
	if totalReplaced == 0 {
		return requestBodyBytes, false, 0
	}

	modifiedBytes, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return requestBodyBytes, false, 0
	}
	return modifiedBytes, true, totalReplaced
}

// sanitizeMessageImages 处理 Anthropic 与 OpenAI messages 中的图片块。
func sanitizeMessageImages(payload map[string]interface{}) int {
	messages, ok := codec.SliceField(payload, "messages")
	if !ok {
		return 0
	}
	replaced := 0
	for _, rawMessage := range messages {
		message, ok := codec.AsMap(rawMessage)
		if !ok {
			continue
		}
		replaced += sanitizeContent(message)
	}
	return replaced
}

// sanitizeResponsesInputImages 处理 Responses input items 中的顶层图片。
func sanitizeResponsesInputImages(payload map[string]interface{}) int {
	items, ok := codec.SliceField(payload, "input")
	if !ok {
		return 0
	}
	replaced := 0
	for _, rawItem := range items {
		item, ok := codec.AsMap(rawItem)
		if !ok {
			continue
		}
		if replaceImageItem(item) {
			replaced++
		}
	}
	return replaced
}

func replaceImageItem(item map[string]interface{}) bool {
	itemType, _ := codec.StringField(item, "type")
	if itemType != "input_image" && itemType != "image" {
		return false
	}
	item["type"] = "input_text"
	item["text"] = UnsupportedImageMarker
	delete(item, "image_url")
	delete(item, "source")
	return true
}

// sanitizeGeminiContentImages 处理 Gemini contents[].parts[] 中的图片。
func sanitizeGeminiContentImages(payload map[string]interface{}) int {
	contents, ok := codec.SliceField(payload, "contents")
	if !ok {
		return 0
	}
	replaced := 0
	for _, rawContent := range contents {
		content, ok := codec.AsMap(rawContent)
		if !ok {
			continue
		}
		parts, ok := codec.SliceField(content, "parts")
		if !ok {
			continue
		}
		for i, rawPart := range parts {
			part, ok := codec.AsMap(rawPart)
			if !ok {
				continue
			}
			if isGeminiImagePart(part) {
				parts[i] = map[string]interface{}{"text": UnsupportedImageMarker}
				replaced++
			}
		}
	}
	return replaced
}

func sanitizeContent(message map[string]interface{}) int {
	blocks, ok := codec.SliceField(message, "content")
	if !ok || len(blocks) == 0 {
		return 0
	}

	replaced := 0
	for _, rawBlock := range blocks {
		block, ok := codec.AsMap(rawBlock)
		if !ok {
			continue
		}
		if replaceImageBlock(block) {
			replaced++
			continue
		}
		replaced += sanitizeToolResultImages(block)
	}
	return replaced
}

// replaceImageBlock 把单个 image / image_url 块改写为文本占位符。
func replaceImageBlock(block map[string]interface{}) bool {
	blockType, _ := codec.StringField(block, "type")
	if blockType != "image" && blockType != "image_url" {
		return false
	}
	block["type"] = "text"
	block["text"] = UnsupportedImageMarker
	delete(block, "source")
	delete(block, "image_url")
	return true
}

// sanitizeToolResultImages 处理嵌套在 tool_result 中的图片。
func sanitizeToolResultImages(block map[string]interface{}) int {
	blockType, _ := codec.StringField(block, "type")
	if blockType != "tool_result" {
		return 0
	}
	nestedBlocks, ok := codec.SliceField(block, "content")
	if !ok {
		return 0
	}
	replaced := 0
	for _, rawNested := range nestedBlocks {
		nested, ok := codec.AsMap(rawNested)
		if !ok {
			continue
		}
		if replaceImageBlock(nested) {
			replaced++
		}
	}
	return replaced
}

func isGeminiImagePart(part map[string]interface{}) bool {
	return hasImageMimeType(part, "inlineData") || hasImageMimeType(part, "fileData")
}

func hasImageMimeType(part map[string]interface{}, key string) bool {
	payload, ok := codec.MapField(part, key)
	if !ok {
		return false
	}
	mime, _ := codec.StringField(payload, "mimeType")
	return strings.HasPrefix(strings.ToLower(mime), "image/")
}
