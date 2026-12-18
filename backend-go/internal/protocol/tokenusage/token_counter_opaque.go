package tokenusage

import (
	"bytes"
	"strings"
)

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
