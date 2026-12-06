package conversion

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// extraParamNumber 与前端校验使用同一套 JSON 数字文法。
// 前导零、正号和残缺小数不当作数字，避免把普通字符串误判成非法 JSON。
var extraParamNumber = regexp.MustCompile(`^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$`)

// reservedExtraParamRoots 是渠道自定义参数不能触碰的顶层字段。
// 它们承载协议转换、会话链、流式用量统计和模型路由，被覆盖会让编排与上游请求不一致。
var reservedExtraParamRoots = map[string]struct{}{
	"model": {}, "stream": {}, "stream_options": {}, "messages": {}, "input": {}, "contents": {},
	"system": {}, "systemInstruction": {}, "system_instruction": {}, "tools": {}, "previous_response_id": {},
}

// NormalizeExtraParams 归一化渠道自定义参数。键是上游请求体里的点号路径，如 seed、generationConfig.topK。
// nil 与空 map 都表示没有参数。键会去掉首尾空白；空路径、保留字段、含通配符的路径、
// 互为前缀的路径（a 与 a.b）和非法值都显式报错，不静默丢弃。
func NormalizeExtraParams(params map[string]string) (map[string]string, error) {
	if len(params) == 0 {
		return nil, nil
	}
	rawKeys := make([]string, 0, len(params))
	for key := range params {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)

	normalized := make(map[string]string, len(rawKeys))
	for _, rawKey := range rawKeys {
		key := strings.TrimSpace(rawKey)
		if err := validateExtraParamPath(key); err != nil {
			return nil, err
		}
		if _, exists := normalized[key]; exists {
			return nil, &OptionsError{Message: fmt.Sprintf("自定义参数名重复: %s", key)}
		}
		value := strings.TrimSpace(params[rawKey])
		if _, err := ParseExtraParamValue(value); err != nil {
			return nil, &OptionsError{Message: fmt.Sprintf("自定义参数 %q 的值无效: %s", key, err.Error())}
		}
		normalized[key] = value
	}
	keys := make([]string, 0, len(normalized))
	for key := range normalized {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for index, key := range keys {
		for _, other := range keys[index+1:] {
			if strings.HasPrefix(other, key+".") {
				return nil, &OptionsError{Message: fmt.Sprintf("自定义参数 %q 与 %q 互相包含，请只保留一个", key, other)}
			}
		}
	}
	return normalized, nil
}

func validateExtraParamPath(key string) error {
	if key == "" {
		return &OptionsError{Message: "自定义参数名不能为空"}
	}
	if strings.ContainsAny(key, "\r\n\\*?#|@") {
		return &OptionsError{Message: fmt.Sprintf("自定义参数名 %q 不能包含换行或 \\ * ? # | @", key)}
	}
	segments := strings.Split(key, ".")
	for _, segment := range segments {
		if strings.TrimSpace(segment) == "" || segment != strings.TrimSpace(segment) {
			return &OptionsError{Message: fmt.Sprintf("自定义参数名 %q 含有空的路径段", key)}
		}
	}
	if _, reserved := reservedExtraParamRoots[segments[0]]; reserved {
		return &OptionsError{Message: fmt.Sprintf("自定义参数不能使用保留字段 %q", segments[0])}
	}
	return nil
}

// ParseExtraParams 把已保存的文本参数解析成可写入 JSON 的值。
func ParseExtraParams(params map[string]string) (map[string]interface{}, error) {
	normalized, err := NormalizeExtraParams(params)
	if err != nil {
		return nil, err
	}
	parsed := make(map[string]interface{}, len(normalized))
	for key, value := range normalized {
		typed, err := ParseExtraParamValue(value)
		if err != nil {
			return nil, &OptionsError{Message: fmt.Sprintf("自定义参数 %q 的值无效: %s", key, err.Error())}
		}
		parsed[key] = typed
	}
	return parsed, nil
}

// ParseExtraParamValue 按文本推断 JSON 类型：true/false/null、JSON 数字、对象和数组按对应类型，
// 其余是字符串。强制字符串时保存带引号的 JSON 字符串，例如 "false"。
func ParseExtraParamValue(raw string) (interface{}, error) {
	if raw == "" || !extraParamLooksStructured(raw) {
		return raw, nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("不是合法 JSON")
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		return nil, fmt.Errorf("不是合法 JSON")
	}
	return value, nil
}

func extraParamLooksStructured(value string) bool {
	switch value {
	case "true", "false", "null":
		return true
	}
	if extraParamNumber.MatchString(value) {
		return true
	}
	switch value[0] {
	case '{', '[', '"':
		return true
	default:
		return false
	}
}
