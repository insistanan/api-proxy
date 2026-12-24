package clients

import (
	"bytes"
	"fmt"
	"reflect"
	"regexp"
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
	start, end := 0, len(lines)
	providerField := len(path) > 1
	if providerField {
		start = -1
	}
	for index, line := range lines {
		if !code[index] {
			continue
		}
		if providerField {
			if id, ok := parseCodexProviderHeader(line); ok && id == path[1] {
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
	literal := ""
	switch typed := value.(type) {
	case nil:
	case string:
		literal = quoteTOMLString(typed)
		if providerField {
			literal = strconv.Quote(typed)
		}
	case bool:
		literal = strconv.FormatBool(typed)
	default:
		return nil, fmt.Errorf("不支持的 TOML 字段值类型 %T", value)
	}
	if start < 0 {
		if value == nil {
			return nil, fmt.Errorf("provider %q 不存在，Base URL 不能为空", path[1])
		}
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		provider := path[1]
		if !codexProviderID.MatchString(provider) {
			provider = strconv.Quote(provider)
		}
		lines = append(lines, "[model_providers."+provider+"]", key+" = "+literal, "")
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
	for _, key := range path[:len(path)-1] {
		child, exists := object[key]
		if !exists {
			child = make(map[string]interface{})
			object[key] = child
		}
		var ok bool
		object, ok = child.(map[string]interface{})
		if !ok {
			return fmt.Errorf("TOML 字段 %s 的父节点不是表", strings.Join(path, "."))
		}
	}
	key := path[len(path)-1]
	if value == nil {
		delete(object, key)
	} else {
		object[key] = value
	}
	if !reflect.DeepEqual(expected, actual) {
		return fmt.Errorf("无法无损修改 TOML 字段 %s，请检查该字段的表达形式", strings.Join(path, "."))
	}
	return nil
}
