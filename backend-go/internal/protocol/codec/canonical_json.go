package codec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"unicode/utf8"
)

var canonicalBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 0, 1024)
		return &buf
	},
}

// CanonicalJSON 将任意结构做结构化 JSON 归一化（键排序、稳定序列化），用于生成缓存键 / 指纹。
// 数值为 NaN/Inf 或非法 json.Number 时返回错误，调用方不得以空串代替指纹。
func CanonicalJSON(v interface{}) (string, error) {
	bp := canonicalBufPool.Get().(*[]byte)
	buf, err := AppendCanonicalJSON((*bp)[:0], v)
	if err != nil {
		if cap(buf) <= 64*1024 {
			*bp = buf[:0]
			canonicalBufPool.Put(bp)
		}
		return "", err
	}
	result := string(buf)
	if cap(buf) <= 64*1024 {
		*bp = buf[:0]
		canonicalBufPool.Put(bp)
	}
	return result, nil
}

// CanonicalSHA256Hex 对规范化后的 JSON 直接计算 SHA-256 十六进制摘要，避免为指纹分配大字符串。
func CanonicalSHA256Hex(v interface{}) (string, error) {
	bp := canonicalBufPool.Get().(*[]byte)
	buf, err := AppendCanonicalJSON((*bp)[:0], v)
	if err != nil {
		if cap(buf) <= 64*1024 {
			*bp = buf[:0]
			canonicalBufPool.Put(bp)
		}
		return "", err
	}
	sum := sha256.Sum256(buf)
	if cap(buf) <= 64*1024 {
		*bp = buf[:0]
		canonicalBufPool.Put(bp)
	}
	return hex.EncodeToString(sum[:]), nil
}

// AppendCanonicalJSON 将 v 的键排序规范化 JSON 追加写入 dst，避免递归字符串拼接与重复编解码。
func AppendCanonicalJSON(dst []byte, v interface{}) ([]byte, error) {
	switch value := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case string:
		return AppendJSONString(dst, value), nil
	case bool:
		if value {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case int:
		return strconv.AppendInt(dst, int64(value), 10), nil
	case int64:
		return strconv.AppendInt(dst, value, 10), nil
	case int32:
		return strconv.AppendInt(dst, int64(value), 10), nil
	case uint:
		return strconv.AppendUint(dst, uint64(value), 10), nil
	case uint64:
		return strconv.AppendUint(dst, value, 10), nil
	case uint32:
		return strconv.AppendUint(dst, uint64(value), 10), nil
	case float64, float32, json.Number:
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("规范化 JSON 数值失败: %w", err)
		}
		return append(dst, data...), nil
	case []string:
		dst = append(dst, '[')
		for i, item := range value {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = AppendJSONString(dst, item)
		}
		return append(dst, ']'), nil
	case []map[string]interface{}:
		dst = append(dst, '[')
		for i, item := range value {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendCanonicalMap(dst, item)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case []interface{}:
		dst = append(dst, '[')
		for i, item := range value {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = AppendCanonicalJSON(dst, item)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case map[string]interface{}:
		return appendCanonicalMap(dst, value)
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("编码待归一化的 JSON: %w", err)
		}
		var normalized interface{}
		if err := json.Unmarshal(data, &normalized); err != nil {
			return nil, fmt.Errorf("解码待归一化的 JSON: %w", err)
		}
		return AppendCanonicalJSON(dst, normalized)
	}
}

func appendCanonicalMap(dst []byte, value map[string]interface{}) ([]byte, error) {
	if value == nil {
		return append(dst, "null"...), nil
	}
	var stackKeys [16]string
	var keys []string
	if len(value) <= len(stackKeys) {
		keys = stackKeys[:0]
	} else {
		keys = make([]string, 0, len(value))
	}
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	dst = append(dst, '{')
	for i, key := range keys {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = AppendJSONString(dst, key)
		dst = append(dst, ':')
		var err error
		dst, err = AppendCanonicalJSON(dst, value[key])
		if err != nil {
			return nil, err
		}
	}
	return append(dst, '}'), nil
}

const hexDigits = "0123456789abcdef"

// AppendJSONString 以与 encoding/json.Marshal 完全逐字节一致的规则（含 HTML 与 U+2028/U+2029 转义）
// 将字符串编码写入 dst，零反射零中间分配。
func AppendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '\\' && b != '"' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\u202`...)
			dst = append(dst, hexDigits[c&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}
