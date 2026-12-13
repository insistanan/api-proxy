package tokenusage

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

func gjsonResponsesInputContainsOpaque(input gjson.Result) bool {
	if !input.Exists() || input.Type == gjson.Null {
		return false
	}
	switch {
	case input.Type == gjson.String:
		return isDataURL(input.Str)
	case input.IsArray():
		found := false
		input.ForEach(func(_, item gjson.Result) bool {
			if item.IsObject() {
				if gjsonResponsesInputItemContainsOpaque(item) {
					found = true
					return false
				}
				return true
			}
			if gjsonValueContainsOpaque(item) {
				found = true
				return false
			}
			return true
		})
		return found
	default:
		return gjsonValueContainsOpaque(input)
	}
}

func gjsonResponsesInputItemContainsOpaque(item gjson.Result) bool {
	var stack [12]gjsonField
	fields := collectGJSONFields(item, stack[:0])
	var itemType string
	if t, ok := findGJSONField(fields, "type"); ok && t.Type == gjson.String {
		itemType = t.Str
	}
	switch itemType {
	case "", "message", "text":
		v, _ := findGJSONField(fields, "content")
		return gjsonValueContainsOpaque(v)
	case "function_call", "tool_search_call":
		name, _ := findGJSONField(fields, "name")
		args, _ := findGJSONField(fields, "arguments")
		return gjsonValueContainsOpaque(name) || gjsonValueContainsOpaque(args)
	case "custom_tool_call":
		val, exists := findGJSONField(fields, "input")
		if !exists || val.Type == gjson.Null {
			val, _ = findGJSONField(fields, "content")
		}
		name, _ := findGJSONField(fields, "name")
		return gjsonValueContainsOpaque(name) || gjsonValueContainsOpaque(val)
	case "tool_call":
		if toolUse, ok := findGJSONField(fields, "tool_use"); ok && toolUse.IsObject() {
			var tuStack [8]gjsonField
			tuFields := collectGJSONFields(toolUse, tuStack[:0])
			name, _ := findGJSONField(tuFields, "name")
			in, _ := findGJSONField(tuFields, "input")
			return gjsonValueContainsOpaque(name) || gjsonValueContainsOpaque(in)
		}
		name, _ := findGJSONField(fields, "name")
		args, _ := findGJSONField(fields, "arguments")
		return gjsonValueContainsOpaque(name) || gjsonValueContainsOpaque(args)
	case "function_call_output", "custom_tool_call_output", "tool_result":
		return gjsonResponsesOutputFieldContainsOpaque(fields)
	case "tool_search_output":
		if gjsonResponsesOutputFieldContainsOpaque(fields) {
			return true
		}
		tools, _ := findGJSONField(fields, "tools")
		return gjsonValueContainsOpaque(tools)
	case "reasoning":
		summary, _ := findGJSONField(fields, "summary")
		content, _ := findGJSONField(fields, "content")
		enc, _ := findGJSONField(fields, "encrypted_content")
		return gjsonValueContainsOpaque(summary) || gjsonValueContainsOpaque(content) || gjsonValueContainsOpaque(enc)
	default:
		return gjsonObjectEntriesContainsOpaque(fields)
	}
}

func gjsonResponsesOutputFieldContainsOpaque(fields []gjsonField) bool {
	if out, ok := findGJSONField(fields, "output"); ok && out.Type != gjson.Null {
		return gjsonValueContainsOpaque(out)
	}
	content, _ := findGJSONField(fields, "content")
	return gjsonValueContainsOpaque(content)
}

func gjsonValueContainsOpaque(val gjson.Result) bool {
	if !val.Exists() {
		return false
	}
	switch val.Type {
	case gjson.String:
		return isDataURL(val.Str)
	case gjson.JSON:
		if val.IsArray() {
			found := false
			val.ForEach(func(_, elem gjson.Result) bool {
				if gjsonValueContainsOpaque(elem) {
					found = true
					return false
				}
				return true
			})
			return found
		}
		if val.IsObject() {
			var stack [12]gjsonField
			fields := collectGJSONFields(val, stack[:0])
			return gjsonObjectEntriesContainsOpaque(fields)
		}
	}
	return false
}

func gjsonObjectEntriesContainsOpaque(fields []gjsonField) bool {
	if _, ok := firstGJSONObject(fields, "inlineData", "inline_data"); ok {
		return true
	}
	if fileData, ok := firstGJSONObject(fields, "fileData", "file_data"); ok && looksLikeMediaFileDataGJSON(fileData) {
		return true
	}
	if typeVal, ok := findGJSONField(fields, "type"); ok && typeVal.Type == gjson.String && typeVal.Str != "" {
		switch normalizeLowerTrim(typeVal.Str) {
		case "image", "image_url", "input_image", "input_audio", "audio", "video", "input_file", "file":
			return true
		case "document":
			source, ok := findGJSONField(fields, "source")
			if !ok || !source.IsObject() {
				return true
			}
			var srcStack [8]gjsonField
			srcFields := collectGJSONFields(source, srcStack[:0])
			var sourceType string
			if st, ok := findGJSONField(srcFields, "type"); ok && st.Type == gjson.String {
				sourceType = normalizeLowerTrim(st.Str)
			}
			switch sourceType {
			case "text":
				return false
			case "content":
				content, _ := findGJSONField(srcFields, "content")
				return gjsonValueContainsOpaque(content)
			default:
				return true
			}
		}
	}
	for i := range fields {
		if isBinaryPayloadKey(fields[i].key) {
			val := fields[i].val
			switch {
			case val.Type == gjson.String:
				if isDataURL(val.Str) || isOpaqueBase64(val.Str) {
					return true
				}
			case val.IsObject():
				if url := firstGJSONString(val, "url", "image_url"); url != "" && isDataURL(url) {
					return true
				}
				if gjsonValueContainsOpaque(val) {
					return true
				}
			default:
				if gjsonValueContainsOpaque(val) {
					return true
				}
			}
			continue
		}
		if gjsonValueContainsOpaque(fields[i].val) {
			return true
		}
	}
	return false
}

func estimateString(s string) (int, bool) {
	if isDataURL(s) {
		return dataURLQuota(s), true
	}
	return EstimateTokens(s), false
}

func estimateBytesString(b []byte) (int, bool) {
	if isDataURLBytes(b) {
		return dataURLQuota(string(b)), true
	}
	return estimateBytesTokens(b), false
}

func normalizeLowerTrim(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return strings.ToLower(s)
		}
	}
	return s
}

func isBinaryPayloadKey(key string) bool {
	switch key {
	case "data", "file_data", "filedata", "b64_json", "image_url":
		return true
	}
	switch normalizeLowerTrim(key) {
	case "data", "file_data", "filedata", "b64_json", "image_url":
		return true
	default:
		return false
	}
}

func hasDataURLPrefix(trimmed string) bool {
	return len(trimmed) >= 5 &&
		(trimmed[0] == 'd' || trimmed[0] == 'D') &&
		(trimmed[1] == 'a' || trimmed[1] == 'A') &&
		(trimmed[2] == 't' || trimmed[2] == 'T') &&
		(trimmed[3] == 'a' || trimmed[3] == 'A') &&
		trimmed[4] == ':'
}

func isDataURL(s string) bool {
	trimmed := strings.TrimSpace(s)
	if !hasDataURLPrefix(trimmed) {
		return false
	}
	comma := strings.IndexByte(trimmed[5:], ',')
	return comma >= 0 && 5+comma+1 < len(trimmed)
}

func isDataURLBytes(b []byte) bool {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) < 6 {
		return false
	}
	if (trimmed[0] != 'd' && trimmed[0] != 'D') ||
		(trimmed[1] != 'a' && trimmed[1] != 'A') ||
		(trimmed[2] != 't' && trimmed[2] != 'T') ||
		(trimmed[3] != 'a' && trimmed[3] != 'A') ||
		trimmed[4] != ':' {
		return false
	}
	comma := bytes.IndexByte(trimmed[5:], ',')
	return comma >= 0 && 5+comma+1 < len(trimmed)
}

func dataURLQuota(s string) int {
	return quotaForMIME(dataURLMediaType(s))
}

func dataURLMediaType(s string) string {
	trimmed := strings.TrimSpace(s)
	if !hasDataURLPrefix(trimmed) {
		return ""
	}
	rest := trimmed[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return ""
	}
	header := rest[:comma]
	if semi := strings.IndexByte(header, ';'); semi >= 0 {
		header = header[:semi]
	}
	return normalizeLowerTrim(header)
}

func isOpaqueBase64(s string) bool {
	if len(s) < 512 {
		return false
	}
	checked := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\n', '\r':
			continue
		}
		if !isBase64Char(c) {
			return false
		}
		checked++
		if checked >= 512 {
			return true
		}
	}
	return checked >= 512
}

func isBase64Char(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '+' || c == '/' || c == '='
}
