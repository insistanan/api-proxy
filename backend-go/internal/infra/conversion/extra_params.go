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

// 非图片渠道的参数名是点号路径，Images 的参数名是原生字段。
type extraParamKind bool

const (
	conversationParams extraParamKind = false
	imagesParams       extraParamKind = true
)

func NormalizeExtraParams(params map[string]string) (map[string]string, error) {
	normalized, _, err := collectExtraParams(params, conversationParams, false)
	return normalized, err
}

func NormalizeImagesExtraParams(params map[string]string) (map[string]string, error) {
	normalized, _, err := collectExtraParams(params, imagesParams, false)
	return normalized, err
}

func ParseExtraParams(params map[string]string) (map[string]any, error) {
	_, parsed, err := collectExtraParams(params, conversationParams, true)
	return parsed, err
}

// PreparseExtraParams 在配置发布阶段预解析自定义参数，供请求热路径核对原值后直接复用。
// 遇到无效配置时返回 nil，留待请求期由 ParseExtraParams 报出原始错误。
func PreparseExtraParams(params map[string]string) []ParsedExtraParam {
	if len(params) == 0 {
		return nil
	}
	normalized, parsed, err := collectExtraParams(params, conversationParams, true)
	if err != nil || len(parsed) == 0 {
		return nil
	}
	keys := sortedParamKeys(normalized)
	result := make([]ParsedExtraParam, 0, len(keys))
	for _, key := range keys {
		raw, ok := params[key]
		if !ok {
			raw = normalized[key]
		}
		result = append(result, ParsedExtraParam{Key: key, RawValue: raw, Value: parsed[key]})
	}
	return result
}

func ParseImagesExtraParams(params map[string]string) (map[string]any, error) {
	_, parsed, err := collectExtraParams(params, imagesParams, true)
	return parsed, err
}

func collectExtraParams(params map[string]string, kind extraParamKind, parse bool) (map[string]string, map[string]any, error) {
	var parsed map[string]any
	if parse {
		parsed = make(map[string]any, len(params))
	}
	if len(params) == 0 {
		return nil, parsed, nil
	}
	var prefix string
	validate := validateExtraParamPath
	if kind == imagesParams {
		prefix, validate = "Images ", validateImageParamKey
	}
	keys := sortedParamKeys(params)
	normalized := make(map[string]string, len(keys))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if err := validate(key); err != nil {
			return nil, nil, err
		}
		if _, exists := normalized[key]; exists {
			return nil, nil, &OptionsError{Message: fmt.Sprintf("%s自定义参数名重复: %s", prefix, key)}
		}
		value := strings.TrimSpace(params[rawKey])
		typed, err := ParseExtraParamValue(value)
		if err != nil {
			return nil, nil, &OptionsError{Message: fmt.Sprintf("%s自定义参数 %q 的值无效: %s", prefix, key, err)}
		}
		normalized[key] = value
		if parse {
			parsed[key] = typed
		}
	}
	if kind == conversationParams {
		keys = keys[:0]
		for key := range normalized {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for index, key := range keys {
			path := key + "."
			after := keys[index+1:]
			if i := sort.SearchStrings(after, path); i < len(after) && strings.HasPrefix(after[i], path) {
				return nil, nil, &OptionsError{Message: fmt.Sprintf("自定义参数 %q 与 %q 互相包含，请只保留一个", key, after[i])}
			}
		}
	}
	return normalized, parsed, nil
}

func sortedParamKeys(params map[string]string) []string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func validateImageParamKey(key string) error {
	switch {
	case key == "":
		return &OptionsError{Message: "Images 自定义参数名不能为空"}
	case strings.ContainsAny(key, "\r\n"):
		return &OptionsError{Message: "Images 自定义参数名不能包含换行"}
	case key == "model" || key == "stream":
		return &OptionsError{Message: fmt.Sprintf("Images 自定义参数不能使用保留字段 %q", key)}
	}
	return nil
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
