package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/protocol/codec"
)

func readClientJSONC(path, invalidRoot string, validate func(map[string]any) error) (map[string]any, []byte, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, nil, err
	}
	if raw == nil {
		return map[string]any{}, nil, nil
	}
	root, err := decodeClientJSONC(raw, invalidRoot)
	if err == nil {
		err = validate(root)
	}
	if err != nil {
		return nil, raw, err
	}
	return root, raw, nil
}

func decodeClientJSONC(raw []byte, invalidRoot string) (map[string]any, error) {
	cleaned, err := normalizeJSONC(raw)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(cleaned, &root); err != nil {
		return nil, fmt.Errorf("JSON/JSONC 格式无效: %w", err)
	}
	if root == nil {
		return nil, errors.New(invalidRoot)
	}
	return root, nil
}

func marshalClientJSON(client string, value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化 %s 配置失败: %w", client, err)
	}
	return append(data, '\n'), nil
}

func writeClientJSON(path, client string, previous []byte, value any) ([]byte, error) {
	data, err := marshalClientJSON(client, value)
	if err != nil {
		return nil, err
	}
	return data, filetxn.Replace(path, previous, data, filepath.Dir(path), 0600)
}

// normalizeJSONC keeps quoted strings intact and strips comments before looking for trailing commas.
func normalizeJSONC(raw []byte) ([]byte, error) {
	cleaned := make([]byte, 0, len(raw))
	for start := 0; ; {
		comment := jsoncComment(raw, start)
		if comment < 0 {
			cleaned = append(cleaned, raw[start:]...)
			break
		}
		cleaned = append(cleaned, raw[start:comment]...)
		start = comment + 2
		if raw[comment+1] == '/' {
			end := bytes.IndexAny(raw[start:], "\r\n")
			if end < 0 {
				break
			}
			start += end
		} else {
			end := bytes.Index(raw[start:], []byte("*/"))
			if end < 0 {
				return nil, errors.New("JSONC 块注释没有结束")
			}
			start += end + 2
		}
	}
	n := 0
	for i := 0; i < len(cleaned); {
		next := i + 1
		switch cleaned[i] {
		case '"':
			next = jsoncStringEnd(cleaned, i)
		case ',':
			rest := bytes.TrimLeft(cleaned[next:], " \t\r\n")
			if len(rest) > 0 && (rest[0] == '}' || rest[0] == ']') {
				i = next
				continue
			}
		}
		n += copy(cleaned[n:], cleaned[i:next])
		i = next
	}
	return cleaned[:n], nil
}

func isJSONC(raw []byte) bool { return jsoncComment(raw, 0) >= 0 }

func jsoncComment(raw []byte, start int) int {
	for i := start; i+1 < len(raw); {
		switch {
		case raw[i] == '"':
			i = jsoncStringEnd(raw, i)
		case raw[i] == '/' && (raw[i+1] == '/' || raw[i+1] == '*'):
			return i
		default:
			i++
		}
	}
	return -1
}

func jsoncStringEnd(raw []byte, quote int) int {
	for i := quote + 1; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			return i + 1
		case '\\':
			i++
		}
	}
	return len(raw)
}

// 以下访问器仅用于通过结构校验后的受管理字段。
func objectValue(value interface{}) map[string]interface{} {
	if object, ok := value.(map[string]interface{}); ok {
		return object
	}
	return make(map[string]interface{})
}

func stringMapValue(value interface{}) map[string]string {
	object := objectValue(value)
	result := make(map[string]string, len(object))
	for key, raw := range object {
		if value := codec.StringValue(raw); value != "" {
			result[key] = value
		}
	}
	return result
}

func copyObject(source map[string]interface{}) map[string]interface{} {
	if source == nil {
		return map[string]interface{}{}
	}
	return maps.Clone(source)
}

func intValue(value interface{}) int {
	number, ok := value.(float64)
	if !ok {
		return 0
	}
	return int(number)
}

func setOptionalString(object map[string]interface{}, key, value string) {
	if value = strings.TrimSpace(value); value == "" {
		delete(object, key)
		return
	}
	object[key] = value
}

func setOptionalObject[T any](object map[string]interface{}, key string, value map[string]T) {
	if len(value) == 0 {
		delete(object, key)
		return
	}
	object[key] = value
}
