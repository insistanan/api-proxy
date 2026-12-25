// 日志正文清洗与有界缓冲。

package logbody

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// MaxBodyBytes 日志正文的解析输入与最终输出上限。
const MaxBodyBytes = 1 << 20

var dataURLPattern = regexp.MustCompile(`data:[^,\s]+;base64,[A-Za-z0-9+/=]+`)

func omittedImagePlaceholder(mediaType string, payload string) string {
	mediaType = strings.TrimSpace(mediaType)
	if mediaType == "" {
		mediaType = "image"
	}
	return fmt.Sprintf("[omitted image; media_type=%s; bytes=%d]", mediaType, len(payload))
}

// OmittedBodyWithLimit 保留实际采集上限，避免自定义小上限仍显示为 1 MiB。
func OmittedBodyWithLimit(originalBytes, limit int) string {
	if originalBytes <= 0 {
		return fmt.Sprintf("[正文已省略：原始大小未知，超过 %d 字节日志上限]", limit)
	}
	return fmt.Sprintf("[正文已省略：原始大小 %d 字节，超过 %d 字节日志上限]", originalBytes, limit)
}

// PrepareBody 先限制解析输入，再替换图片和敏感占位符，最后限制输出大小。
// 大于 1MiB 的原始正文只记录省略说明，避免日志处理分配完整的媒体对象树。
func PrepareBody(raw []byte) (body string, originalBytes int, truncated bool) {
	return PrepareBodyWithLimit(raw, MaxBodyBytes)
}

func PrepareBodyWithLimit(raw []byte, limit int) (body string, originalBytes int, truncated bool) {
	// 非正或超过上限的 limit 回落到 MaxBodyBytes。
	if limit <= 0 || limit > MaxBodyBytes {
		limit = MaxBodyBytes
	}
	originalBytes = len(raw)
	if originalBytes == 0 {
		return "", 0, false
	}
	if originalBytes > limit {
		return OmittedBodyWithLimit(originalBytes, limit), originalBytes, true
	}
	working := raw
	if bytes.Contains(working, []byte("MASKED_")) {
		working = []byte(codec.RedactSensitivePlaceholdersForLog(string(working)))
	}
	sanitized := stripImages(working)
	if len(sanitized) <= limit {
		return string(sanitized), originalBytes, false
	}
	return string(sanitized[:limit]), originalBytes, true
}

func firstNonSpaceByte(raw []byte) byte {
	for _, b := range raw {
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return b
		}
	}
	return 0
}

func hexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// containsSuspiciousASCIIEscape 检查是否存在可隐藏媒体字段名或 data: 前缀的 \u00XX 转义
// （数字、冒号、字母、下划线），跳过中文 \u4e00+ 与 Go 默认 HTML 转义 \u003c/\u003e/\u0026。
func containsSuspiciousASCIIEscape(raw []byte) bool {
	marker := []byte(`\u00`)
	rest := raw
	for {
		idx := bytes.Index(rest, marker)
		if idx < 0 || idx+6 > len(rest) {
			return false
		}
		hi, ok1 := hexNibble(rest[idx+4])
		lo, ok2 := hexNibble(rest[idx+5])
		if ok1 && ok2 {
			ch := (hi << 4) | lo
			if (ch >= '0' && ch <= ':') || (ch >= 'A' && ch <= 'Z') || ch == '_' || (ch >= 'a' && ch <= 'z') {
				return true
			}
		}
		rest = rest[idx+4:]
	}
}

func mayContainJSONImagePayload(raw []byte) bool {
	if bytes.Contains(raw, []byte("b64")) ||
		bytes.Contains(raw, []byte("data:")) ||
		containsSuspiciousASCIIEscape(raw) {
		return true
	}
	if !bytes.Contains(raw, []byte(`"data"`)) {
		return false
	}
	return bytes.Contains(raw, []byte("inline")) || bytes.Contains(raw, []byte(`"source"`))
}

func mayContainTextImageDataURL(raw []byte) bool {
	if bytes.Contains(raw, []byte(";base64,")) {
		return true
	}
	if bytes.HasPrefix(raw, []byte("data:image/")) {
		return bytes.IndexByte(raw[11:], ',') >= 0
	}
	return false
}

func stripImages(raw []byte) []byte {
	first := firstNonSpaceByte(raw)
	if first != '{' && first != '[' {
		if !mayContainTextImageDataURL(raw) {
			return raw
		}
		if replaced, did := replaceImageString(string(raw)); did {
			return []byte(replaced)
		}
		return raw
	}
	if !mayContainJSONImagePayload(raw) {
		return raw
	}
	var payload interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		if !mayContainTextImageDataURL(raw) {
			return raw
		}
		if replaced, did := replaceImageString(string(raw)); did {
			return []byte(replaced)
		}
		return raw
	}
	if !stripImagesValue(payload) {
		return raw
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		if replaced, did := replaceImageString(string(raw)); did {
			return []byte(replaced)
		}
		return raw
	}
	return encoded
}

func stripImagesValue(value interface{}) bool {
	modified := false
	switch typed := value.(type) {
	case []interface{}:
		for index, item := range typed {
			if text, ok := item.(string); ok {
				if replaced, did := replaceImageString(text); did {
					typed[index] = replaced
					modified = true
					continue
				}
			}
			if stripImagesValue(item) {
				modified = true
			}
		}
	case map[string]interface{}:
		if stripImagesObject(typed) {
			modified = true
		}
	}
	return modified
}

func stripImagesObject(object map[string]interface{}) bool {
	modified := false
	if payload, ok := object["b64_json"].(string); ok && payload != "" {
		object["b64_json"] = omittedImagePlaceholder("image", payload)
		modified = true
	}
	if payload, ok := object["b64Json"].(string); ok && payload != "" {
		object["b64Json"] = omittedImagePlaceholder("image", payload)
		modified = true
	}

	for _, key := range []string{"inlineData", "inline_data"} {
		nested, ok := object[key].(map[string]interface{})
		if !ok {
			continue
		}
		if payload, ok := nested["data"].(string); ok && payload != "" {
			nested["data"] = omittedImagePlaceholder(firstString(nested, "mimeType", "mime_type", "mediaType", "media_type"), payload)
			modified = true
		}
	}

	if source, ok := object["source"].(map[string]interface{}); ok {
		sourceType, _ := source["type"].(string)
		if strings.EqualFold(strings.TrimSpace(sourceType), "base64") {
			if payload, ok := source["data"].(string); ok && payload != "" {
				source["data"] = omittedImagePlaceholder(firstString(source, "media_type", "mediaType", "mimeType"), payload)
				modified = true
			}
		}
		if url, ok := source["url"].(string); ok {
			if replaced, did := replaceImageString(url); did {
				source["url"] = replaced
				modified = true
			}
		}
	}

	if replaceMappedString(object, "image_url") {
		modified = true
	}
	if nested, ok := object["image_url"].(map[string]interface{}); ok {
		if replaceMappedString(nested, "url") {
			modified = true
		}
	}
	if replaceMappedString(object, "imageUrl") {
		modified = true
	}
	if nested, ok := object["imageUrl"].(map[string]interface{}); ok {
		if replaceMappedString(nested, "url") {
			modified = true
		}
	}
	if replaceMappedString(object, "url") {
		modified = true
	}

	for key, child := range object {
		if text, ok := child.(string); ok {
			if replaced, did := replaceImageString(text); did {
				object[key] = replaced
				modified = true
			}
			continue
		}
		if stripImagesValue(child) {
			modified = true
		}
	}
	return modified
}

func replaceMappedString(object map[string]interface{}, key string) bool {
	text, ok := object[key].(string)
	if !ok || text == "" {
		return false
	}
	if replaced, did := replaceImageString(text); did {
		object[key] = replaced
		return true
	}
	return false
}

func stripImagesInText(text string) string {
	if replaced, changed := replaceImageString(text); changed {
		return replaced
	}
	return text
}

func replaceImageString(text string) (string, bool) {
	if !strings.Contains(text, "data:") {
		return text, false
	}
	// SSE 也以 data: 开头且 JSON 内含逗号，只有图片媒体类型才是整段图片 URL。
	if mediaType, data, ok := visionmedia.ParseImageDataURL(text); ok && strings.HasPrefix(mediaType, "image/") {
		return omittedImagePlaceholder(mediaType, data), true
	}
	if !dataURLPattern.MatchString(text) {
		return text, false
	}
	replaced := dataURLPattern.ReplaceAllStringFunc(text, func(match string) string {
		mediaType, data, ok := visionmedia.ParseImageDataURL(match)
		if !ok {
			return omittedImagePlaceholder("image", match)
		}
		return omittedImagePlaceholder(mediaType, data)
	})
	return replaced, replaced != text
}

func firstString(object map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		value, ok := object[key].(string)
		if ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// Buffer 仅用于日志正文；超过预算后继续记账，不再保存内容。
type Buffer struct {
	Limit         int
	Truncated     bool
	OriginalBytes int
	data          strings.Builder
}

func (b *Buffer) WriteString(value string) (int, error) {
	n := len(value)
	b.OriginalBytes += n
	remaining := max(0, b.Limit-b.data.Len())
	if len(value) > remaining {
		b.Truncated = true
		value = value[:remaining]
	}
	b.data.WriteString(value)
	return n, nil
}
func (b *Buffer) Len() int       { return b.data.Len() }
func (b *Buffer) String() string { return b.data.String() }
