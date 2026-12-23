package conversion

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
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

// PreparedParams 与规整后的参数表对应，值只读；修改渠道副本后不可沿用旧值。
type PreparedParams []ParsedExtraParam

func (p PreparedParams) Matches(params map[string]string) bool {
	if len(p) != len(params) {
		return false
	}
	for _, item := range p {
		if raw, ok := params[item.Key]; !ok || raw != item.RawValue {
			return false
		}
	}
	return true
}

func PrepareExtraParams(params map[string]string) (map[string]string, PreparedParams, error) {
	return collectExtraParams(params, conversationParams)
}

func PrepareImagesExtraParams(params map[string]string) (map[string]string, PreparedParams, error) {
	return collectExtraParams(params, imagesParams)
}

func collectExtraParams(params map[string]string, kind extraParamKind) (map[string]string, PreparedParams, error) {
	if len(params) == 0 {
		return nil, nil, nil
	}
	parsed := make(PreparedParams, 0, len(params))
	var prefix string
	validate := validateExtraParamPath
	if kind == imagesParams {
		prefix, validate = "Images ", validateImageParamKey
	}
	for key, raw := range params {
		parsed = append(parsed, ParsedExtraParam{Key: strings.TrimSpace(key), RawValue: strings.TrimSpace(raw)})
	}
	slices.SortFunc(parsed, func(a, b ParsedExtraParam) int { return strings.Compare(a.Key, b.Key) })
	normalized := make(map[string]string, len(parsed))
	for i, item := range parsed {
		key, value := item.Key, item.RawValue
		if err := validate(key); err != nil {
			return nil, nil, err
		}
		if _, exists := normalized[key]; exists {
			return nil, nil, &OptionsError{Message: fmt.Sprintf("%s自定义参数名重复: %s", prefix, key)}
		}
		if kind == conversationParams {
			// 排序后所有父路径都在当前键之前，无需为每个键再搜索后续列表。
			for pos, ch := range key {
				if ch == '.' {
					if _, exists := normalized[key[:pos]]; exists {
						return nil, nil, &OptionsError{Message: fmt.Sprintf("自定义参数 %q 与 %q 互相包含，请只保留一个", key[:pos], key)}
					}
				}
			}
		}
		typed, err := ParseExtraParamValue(value)
		if err != nil {
			return nil, nil, &OptionsError{Message: fmt.Sprintf("%s自定义参数 %q 的值无效: %s", prefix, key, err)}
		}
		normalized[key] = value
		parsed[i].Value = typed
	}
	return normalized, parsed, nil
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
