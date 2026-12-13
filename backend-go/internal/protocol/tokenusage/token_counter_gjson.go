package tokenusage

import (
	"strings"

	"github.com/tidwall/gjson"
)

type gjsonField struct {
	key string
	val gjson.Result
}

func collectGJSONFields(obj gjson.Result, dst []gjsonField) []gjsonField {
	obj.ForEach(func(key, value gjson.Result) bool {
		k := key.Str
		for i := range dst {
			if dst[i].key == k {
				dst[i].val = value
				return true
			}
		}
		dst = append(dst, gjsonField{key: k, val: value})
		return true
	})
	return dst
}

func findGJSONField(fields []gjsonField, key string) (gjson.Result, bool) {
	for i := range fields {
		if fields[i].key == key {
			return fields[i].val, true
		}
	}
	return gjson.Result{}, false
}

func firstGJSONObject(fields []gjsonField, k1, k2 string) (gjson.Result, bool) {
	if v, ok := findGJSONField(fields, k1); ok && v.IsObject() {
		return v, true
	}
	if v, ok := findGJSONField(fields, k2); ok && v.IsObject() {
		return v, true
	}
	return gjson.Result{}, false
}

func firstGJSONString(obj gjson.Result, keys ...string) string {
	var stack [8]gjsonField
	fields := collectGJSONFields(obj, stack[:0])
	for _, k := range keys {
		if v, ok := findGJSONField(fields, k); ok && v.Type == gjson.String && v.Str != "" {
			return v.Str
		}
	}
	return ""
}

func estimateGJSONMessagesTokens(messages gjson.Result) (int, bool) {
	if !messages.Exists() || messages.Type == gjson.Null {
		return 0, false
	}
	if !messages.IsArray() {
		return estimateGJSONValue(messages)
	}
	total := 0
	opaque := false
	count := 0
	messages.ForEach(func(_, elem gjson.Result) bool {
		count++
		tokens, hasMedia := estimateGJSONValue(elem)
		total += tokens
		opaque = opaque || hasMedia
		return true
	})
	total += 4 * count
	return total, opaque
}

func estimateGJSONResponsesInputTokens(input gjson.Result) (int, bool) {
	if !input.Exists() || input.Type == gjson.Null {
		return 0, false
	}
	switch {
	case input.Type == gjson.String:
		return estimateString(input.Str)
	case input.IsArray():
		total := 0
		opaque := false
		input.ForEach(func(_, item gjson.Result) bool {
			if item.IsObject() {
				total += 4
				tokens, hasMedia := estimateGJSONResponsesInputItem(item)
				total += tokens
				opaque = opaque || hasMedia
				return true
			}
			tokens, hasMedia := estimateGJSONValue(item)
			total += tokens
			opaque = opaque || hasMedia
			return true
		})
		return total, opaque
	default:
		return estimateGJSONValue(input)
	}
}

// estimateGJSONResponsesInputItem 按 Responses item 的实际字段估算 token。
func estimateGJSONResponsesInputItem(item gjson.Result) (int, bool) {
	var stack [12]gjsonField
	fields := collectGJSONFields(item, stack[:0])
	var itemType string
	if t, ok := findGJSONField(fields, "type"); ok && t.Type == gjson.String {
		itemType = t.Str
	}
	switch itemType {
	case "", "message", "text":
		v, _ := findGJSONField(fields, "content")
		return estimateGJSONValue(v)
	case "function_call", "tool_search_call":
		name, _ := findGJSONField(fields, "name")
		args, _ := findGJSONField(fields, "arguments")
		return estimateGJSONPair(name, args)
	case "custom_tool_call":
		val, exists := findGJSONField(fields, "input")
		if !exists || val.Type == gjson.Null {
			val, _ = findGJSONField(fields, "content")
		}
		name, _ := findGJSONField(fields, "name")
		return estimateGJSONPair(name, val)
	case "tool_call":
		if toolUse, ok := findGJSONField(fields, "tool_use"); ok && toolUse.IsObject() {
			var tuStack [8]gjsonField
			tuFields := collectGJSONFields(toolUse, tuStack[:0])
			name, _ := findGJSONField(tuFields, "name")
			in, _ := findGJSONField(tuFields, "input")
			return estimateGJSONPair(name, in)
		}
		name, _ := findGJSONField(fields, "name")
		args, _ := findGJSONField(fields, "arguments")
		return estimateGJSONPair(name, args)
	case "function_call_output", "custom_tool_call_output", "tool_result":
		return estimateGJSONResponsesOutputField(fields)
	case "tool_search_output":
		total, opaque := estimateGJSONResponsesOutputField(fields)
		tools, _ := findGJSONField(fields, "tools")
		tokens, hasMedia := estimateGJSONValue(tools)
		return total + tokens, opaque || hasMedia
	case "reasoning":
		summary, _ := findGJSONField(fields, "summary")
		content, _ := findGJSONField(fields, "content")
		enc, _ := findGJSONField(fields, "encrypted_content")
		t1, o1 := estimateGJSONValue(summary)
		t2, o2 := estimateGJSONValue(content)
		t3, o3 := estimateGJSONValue(enc)
		return t1 + t2 + t3, o1 || o2 || o3
	default:
		return estimateGJSONObjectEntries(fields, "", "")
	}
}

func estimateGJSONPair(a, b gjson.Result) (int, bool) {
	t1, o1 := estimateGJSONValue(a)
	t2, o2 := estimateGJSONValue(b)
	return t1 + t2, o1 || o2
}

func estimateGJSONResponsesOutputField(fields []gjsonField) (int, bool) {
	if out, ok := findGJSONField(fields, "output"); ok && out.Type != gjson.Null {
		return estimateGJSONValue(out)
	}
	content, _ := findGJSONField(fields, "content")
	return estimateGJSONValue(content)
}

func estimateGJSONValue(val gjson.Result) (int, bool) {
	if !val.Exists() {
		return 0, false
	}
	switch val.Type {
	case gjson.String:
		return estimateString(val.Str)
	case gjson.JSON:
		if val.IsArray() {
			total := 0
			opaque := false
			val.ForEach(func(_, elem gjson.Result) bool {
				tokens, hasMedia := estimateGJSONValue(elem)
				total += tokens
				opaque = opaque || hasMedia
				return true
			})
			return total, opaque
		}
		if val.IsObject() {
			return estimateGJSONObject(val)
		}
	}
	return 0, false
}

func estimateGJSONObject(obj gjson.Result) (int, bool) {
	var stack [12]gjsonField
	fields := collectGJSONFields(obj, stack[:0])
	return estimateGJSONObjectEntries(fields, "", "")
}

func estimateGJSONObjectEntries(fields []gjsonField, skip1, skip2 string) (int, bool) {
	if inline, ok := firstGJSONObject(fields, "inlineData", "inline_data"); ok {
		tokens, opaque := estimateGJSONInlineMedia(inline)
		rest, restOpaque := estimateGJSONObjectFields(fields, "inlineData", "inline_data", skip1, skip2)
		return tokens + rest, opaque || restOpaque
	}
	if fileData, ok := firstGJSONObject(fields, "fileData", "file_data"); ok && looksLikeMediaFileDataGJSON(fileData) {
		tokens, opaque := estimateGJSONFileData(fileData)
		rest, restOpaque := estimateGJSONObjectFields(fields, "fileData", "file_data", skip1, skip2)
		return tokens + rest, opaque || restOpaque
	}

	if typeVal, ok := findGJSONField(fields, "type"); ok && typeVal.Type == gjson.String && typeVal.Str != "" {
		itemType := normalizeLowerTrim(typeVal.Str)
		switch itemType {
		case "image", "image_url", "input_image", "input_audio", "audio", "video":
			return estimatedImageTokens + estimateGJSONMediaSideText(fields), true
		case "document":
			return estimateGJSONDocument(fields)
		case "input_file", "file":
			return estimatedFileTokens + estimateGJSONMediaSideText(fields), true
		}
	}

	return estimateGJSONObjectFields(fields, skip1, skip2)
}

func estimateGJSONDocument(fields []gjsonField) (int, bool) {
	extra := estimateGJSONMediaSideText(fields)
	source, ok := findGJSONField(fields, "source")
	if !ok || !source.IsObject() {
		return estimatedFileTokens + extra, true
	}

	var srcStack [8]gjsonField
	srcFields := collectGJSONFields(source, srcStack[:0])
	var sourceType string
	if st, ok := findGJSONField(srcFields, "type"); ok && st.Type == gjson.String {
		sourceType = normalizeLowerTrim(st.Str)
	}
	switch sourceType {
	case "text":
		var text string
		if d, ok := findGJSONField(srcFields, "data"); ok && d.Type == gjson.String {
			text = d.Str
		}
		if text == "" {
			if t, ok := findGJSONField(srcFields, "text"); ok && t.Type == gjson.String {
				text = t.Str
			}
		}
		return extra + EstimateTokens(text), false
	case "content":
		content, _ := findGJSONField(srcFields, "content")
		tokens, opaque := estimateGJSONValue(content)
		return extra + tokens, opaque
	default:
		return estimatedFileTokens + extra, true
	}
}

func estimateGJSONInlineMedia(inline gjson.Result) (int, bool) {
	mime := normalizeLowerTrim(firstGJSONString(inline, "mimeType", "mime_type", "media_type"))
	if mime == "" {
		return estimatedImageTokens, true
	}
	return quotaForMIME(mime), true
}

func estimateGJSONFileData(fileData gjson.Result) (int, bool) {
	mime := normalizeLowerTrim(firstGJSONString(fileData, "mimeType", "mime_type", "media_type"))
	return quotaForMIME(mime), true
}

func looksLikeMediaFileDataGJSON(fileData gjson.Result) bool {
	mime := normalizeLowerTrim(firstGJSONString(fileData, "mimeType", "mime_type", "media_type"))
	if mime == "" {
		return false
	}
	return strings.HasPrefix(mime, "image/") ||
		strings.HasPrefix(mime, "audio/") ||
		strings.HasPrefix(mime, "video/") ||
		strings.Contains(mime, "pdf")
}

func quotaForMIME(mime string) int {
	if strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/") {
		return estimatedImageTokens
	}
	return estimatedFileTokens
}

func estimateGJSONMediaSideText(fields []gjsonField) int {
	total := 0
	for i := range fields {
		switch fields[i].key {
		case "title", "context", "filename", "name", "text":
			if fields[i].val.Type == gjson.String {
				total += EstimateTokens(fields[i].val.Str)
			}
		}
	}
	return total
}

func estimateGJSONObjectFields(fields []gjsonField, skips ...string) (int, bool) {
	total := 0
	opaque := false
	for i := range fields {
		key := fields[i].key
		skipped := false
		for _, s := range skips {
			if s != "" && key == s {
				skipped = true
				break
			}
		}
		if skipped {
			continue
		}
		if isBinaryPayloadKey(key) {
			tokens, hasMedia := estimateGJSONBinaryPayload(fields[i].val)
			total += tokens
			opaque = opaque || hasMedia
			continue
		}
		tokens, hasMedia := estimateGJSONValue(fields[i].val)
		total += tokens
		opaque = opaque || hasMedia
	}
	return total, opaque
}

func estimateGJSONBinaryPayload(val gjson.Result) (int, bool) {
	if !val.Exists() {
		return 0, false
	}
	switch {
	case val.Type == gjson.String:
		s := val.Str
		if isDataURL(s) {
			return dataURLQuota(s), true
		}
		if isOpaqueBase64(s) {
			return 0, true
		}
		return EstimateTokens(s), false
	case val.IsObject():
		if url := firstGJSONString(val, "url", "image_url"); url != "" && isDataURL(url) {
			return dataURLQuota(url), true
		}
		return estimateGJSONObject(val)
	default:
		return estimateGJSONValue(val)
	}
}
