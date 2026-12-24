package clients

import (
	"bytes"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// tomlCodeLines 标记处于字符串外的行首，防止提示词中的配置示例被当作真实表头。
func tomlCodeLines(lines []string) []bool {
	code := make([]bool, len(lines))
	var multiline byte
	depth := 0
	for index, line := range lines {
		code[index] = multiline == 0 && depth == 0
		var quote byte
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if multiline != 0 {
				if multiline == '"' && ch == '\\' {
					i++
					continue
				}
				if ch == multiline && i+2 < len(line) && line[i+1] == ch && line[i+2] == ch {
					for i+1 < len(line) && line[i+1] == ch {
						i++
					}
					multiline = 0
				}
				continue
			}
			if quote != 0 {
				if quote == '"' && ch == '\\' {
					i++
					continue
				}
				if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '#' {
				break
			}
			if ch == '"' || ch == '\'' {
				if i+2 < len(line) && line[i+1] == ch && line[i+2] == ch {
					multiline = ch
					i += 2
				} else {
					quote = ch
				}
				continue
			}
			if ch == '[' || ch == '{' {
				depth++
			}
			if ch == ']' || ch == '}' {
				depth--
			}
		}
	}
	return code
}

// editCodexString 只匹配字符串外的字段，编辑后核对完整语义树，保留未托管内容。
func editCodexString(raw []byte, path []string, value *string) ([]byte, error) {
	if value == nil {
		return editCodexValue(raw, path, nil)
	}
	return editCodexValue(raw, path, *value)
}

func editCodexBool(raw []byte, path []string, value *bool) ([]byte, error) {
	if value == nil {
		return editCodexValue(raw, path, nil)
	}
	return editCodexValue(raw, path, *value)
}

func editCodexValue(raw []byte, path []string, value any) ([]byte, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	code := tomlCodeLines(lines)
	tablePath := path[:len(path)-1]
	inTable := len(tablePath) > 0
	start, end := 0, len(lines)
	if inTable {
		start = -1
	}
	for index, line := range lines {
		if !code[index] {
			continue
		}
		if inTable {
			if parsed, ok := parseTOMLTablePath(line); ok && slices.Equal(parsed, tablePath) {
				start = index + 1
				continue
			}
		}
		if start >= 0 && isTOMLTableHeader(line) {
			end = index
			break
		}
	}
	key := path[len(path)-1]
	literal, err := formatTOMLValue(value, inTable)
	if err != nil {
		return nil, err
	}
	if start < 0 {
		if value == nil {
			var validation map[string]interface{}
			if err := toml.Unmarshal(raw, &validation); err != nil {
				return nil, fmt.Errorf("解析 config.toml 失败: %w", err)
			}
			if err := verifyCodexEdit(raw, validation, path, value); err != nil {
				return nil, err
			}
			return raw, nil
		}
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, formatTOMLTableHeader(tablePath), key+" = "+literal, "")
	} else {
		pattern := regexp.MustCompile(`^(\s*)(?:` + regexp.QuoteMeta(key) + `|"` + regexp.QuoteMeta(key) + `"|'` + regexp.QuoteMeta(key) + `')\s*=`)
		index, indent := -1, ""
		for at := start; at < end; at++ {
			if code[at] {
				if match := pattern.FindStringSubmatch(lines[at]); match != nil {
					index, indent = at, match[1]
					break
				}
			}
		}
		switch {
		case index >= 0 && value == nil:
			lines = append(lines[:index], lines[index+1:]...)
		case index >= 0:
			lines[index] = indent + key + " = " + literal
		case value != nil:
			insertAt := end
			for insertAt > start && code[insertAt-1] && (strings.TrimSpace(lines[insertAt-1]) == "" || strings.HasPrefix(strings.TrimSpace(lines[insertAt-1]), "#")) {
				insertAt--
			}
			lines = append(lines[:insertAt], append([]string{key + " = " + literal}, lines[insertAt:]...)...)
		}
	}
	updated := strings.Join(lines, "\n")
	if bytes.Contains(raw, []byte("\r\n")) {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}
	result := []byte(updated)
	var validation map[string]interface{}
	if err := toml.Unmarshal(result, &validation); err != nil {
		return nil, fmt.Errorf("更新后的 config.toml 无效: %w", err)
	}
	if err := verifyCodexEdit(raw, validation, path, value); err != nil {
		return nil, err
	}
	return result, nil
}

func formatTOMLValue(value any, inTable bool) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		if inTable {
			return strconv.Quote(typed), nil
		}
		return quoteTOMLString(typed), nil
	case bool:
		return strconv.FormatBool(typed), nil
	default:
		return "", fmt.Errorf("不支持的 TOML 字段值类型 %T", value)
	}
}

func formatTOMLTableHeader(tablePath []string) string {
	parts := make([]string, len(tablePath))
	for i, segment := range tablePath {
		if codexProviderID.MatchString(segment) {
			parts[i] = segment
		} else {
			parts[i] = strconv.Quote(segment)
		}
	}
	return "[" + strings.Join(parts, ".") + "]"
}

func parseTOMLTablePath(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "[[") {
		return nil, false
	}
	var root map[string]interface{}
	if err := toml.Unmarshal([]byte(trimmed+"\n"), &root); err != nil {
		return nil, false
	}
	var path []string
	current := root
	for {
		if len(current) != 1 {
			return nil, false
		}
		for key, val := range current {
			table, ok := val.(map[string]interface{})
			if !ok {
				return nil, false
			}
			path = append(path, key)
			if len(table) == 0 {
				return path, true
			}
			current = table
		}
	}
}

// verifyCodexEdit 比较完整语义树，保证文本补丁只改变指定字段。
func verifyCodexEdit(previous []byte, actual map[string]interface{}, path []string, value any) error {
	var expected map[string]interface{}
	if err := toml.Unmarshal(previous, &expected); err != nil {
		return err
	}
	if expected == nil {
		expected = make(map[string]interface{})
	}
	if actual == nil {
		actual = make(map[string]interface{})
	}
	object := expected
	missingParent := false
	for _, key := range path[:len(path)-1] {
		child, exists := object[key]
		if !exists {
			if value == nil {
				missingParent = true
				break
			}
			child = make(map[string]interface{})
			object[key] = child
		}
		var ok bool
		object, ok = child.(map[string]interface{})
		if !ok {
			return fmt.Errorf("TOML 字段 %s 的父节点不是表", strings.Join(path, "."))
		}
	}
	if !missingParent {
		key := path[len(path)-1]
		if value == nil {
			delete(object, key)
		} else {
			object[key] = value
		}
	}
	if !reflect.DeepEqual(expected, actual) {
		return fmt.Errorf("无法无损修改 TOML 字段 %s，请检查该字段的表达形式", strings.Join(path, "."))
	}
	return nil
}
