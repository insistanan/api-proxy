package visionmedia

import (
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

// ToGeminiImagePart 与请求校验共用媒体提取规则，避免校验通过后转换时丢图。
func ToGeminiImagePart(block map[string]interface{}, allowFileURI bool) (types.GeminiPart, bool) {
	typ, _ := block["type"].(string)
	uri, mime, data, ok := extractImageParts(block, typ)
	if !ok {
		return types.GeminiPart{}, false
	}
	if data != "" {
		if !strings.ContainsAny(mime, ",;") {
			// Gemini 接收原始 base64，直接借用载荷，避免先拼接再切分整份 data URL。
			return types.GeminiPart{InlineData: &types.GeminiInlineData{MimeType: mime, Data: data}}, true
		}
		// 非标准媒体类型仍沿用 data URL 的既有解析规则。
		uri, _ = extractImageURL(block, typ)
	}
	if mime, data, ok := ParseImageDataURL(uri); ok {
		return types.GeminiPart{InlineData: &types.GeminiInlineData{MimeType: mime, Data: data}}, true
	}
	if allowFileURI {
		mime := DefaultImageMediaType
		if source, ok := block["source"].(map[string]interface{}); ok {
			if value, ok := source["media_type"].(string); ok && value != "" {
				mime = value
			}
		}
		return types.GeminiPart{FileData: &types.GeminiFileData{MimeType: mime, FileURI: uri}}, true
	}
	return types.GeminiPart{}, false
}
