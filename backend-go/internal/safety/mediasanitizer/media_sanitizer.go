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
	payload, ok := codec.DecodeJSONObject(requestBodyBytes)
	if !ok {
		return requestBodyBytes, false, 0
	}

	totalReplaced := sanitizeObjects(payload, "messages", sanitizeMessage) +
		sanitizeObjects(payload, "input", sanitizeInputImage) +
		sanitizeObjects(payload, "contents", sanitizeGeminiParts)
	if totalReplaced == 0 {
		return requestBodyBytes, false, 0
	}

	modifiedBytes, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return requestBodyBytes, false, 0
	}
	return modifiedBytes, true, totalReplaced
}

// 协议数组允许混合文本和对象，只改写命中的对象。
func sanitizeObjects(parent map[string]any, field string, visit func(map[string]any) int) int {
	items, _ := codec.SliceField(parent, field)
	replaced := 0
	for _, raw := range items {
		if item, ok := codec.AsMap(raw); ok {
			replaced += visit(item)
		}
	}
	return replaced
}

func sanitizeMessage(message map[string]any) int {
	return sanitizeObjects(message, "content", func(block map[string]any) int {
		if block["type"] == "tool_result" {
			return sanitizeObjects(block, "content", sanitizeMessageImage)
		}
		return sanitizeMessageImage(block)
	})
}

func sanitizeMessageImage(block map[string]any) int {
	if block["type"] != "image" && block["type"] != "image_url" {
		return 0
	}
	return replaceImage(block, "text")
}

func sanitizeInputImage(item map[string]any) int {
	if item["type"] != "input_image" && item["type"] != "image" {
		return 0
	}
	return replaceImage(item, "input_text")
}

func replaceImage(item map[string]any, textType string) int {
	item["type"] = textType
	item["text"] = UnsupportedImageMarker
	delete(item, "image_url")
	delete(item, "source")
	return 1
}

func sanitizeGeminiParts(content map[string]any) int {
	parts, _ := codec.SliceField(content, "parts")
	replaced := 0
	for i, raw := range parts {
		if part, ok := codec.AsMap(raw); ok && isGeminiImagePart(part) {
			parts[i] = map[string]any{"text": UnsupportedImageMarker}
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
