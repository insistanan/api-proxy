package piroam

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// normalizeJSONC 读取 Pi Roam 的 JSONC 格式：去 BOM、// 行注释与尾逗号，空文件视为空对象。
// 不支持块注释，与 Pi Roam 配置解析规则一致；块注释会留给后续 JSON 解析拒绝。
func normalizeJSONC(raw []byte) ([]byte, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("{}"), nil
	}
	cleaned := make([]byte, 0, len(raw))
	for start := 0; ; {
		comment := jsoncLineComment(raw, start)
		if comment < 0 {
			cleaned = append(cleaned, raw[start:]...)
			break
		}
		cleaned = append(cleaned, raw[start:comment]...)
		start = comment + 2
		end := bytes.IndexAny(raw[start:], "\r\n")
		if end < 0 {
			break
		}
		cleaned = append(cleaned, raw[start+end])
		start += end + 1
	}
	out := make([]byte, 0, len(cleaned))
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
		out = append(out, cleaned[i:next]...)
		i = next
	}
	return out, nil
}

func jsoncLineComment(raw []byte, start int) int {
	for i := start; i+1 < len(raw); {
		switch {
		case raw[i] == '"':
			i = jsoncStringEnd(raw, i)
		case raw[i] == '/' && raw[i+1] == '/':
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

// decodeJSONC 把 Pi Roam models.json 解析为根对象。
func decodeJSONC(raw []byte) (map[string]json.RawMessage, error) {
	cleaned, err := normalizeJSONC(raw)
	if err != nil {
		return nil, err
	}
	root := make(map[string]json.RawMessage)
	if err := json.Unmarshal(cleaned, &root); err != nil {
		return nil, fmt.Errorf("JSON/JSONC 格式无效: %w", err)
	}
	if root == nil {
		return nil, fmt.Errorf("配置根节点必须是 JSON 对象，不能是 null")
	}
	return root, nil
}

func instanceBackupDir(base, instance string) string {
	return filepath.Join(base, instance)
}
