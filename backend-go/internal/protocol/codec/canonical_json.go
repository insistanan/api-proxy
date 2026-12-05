package codec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// CanonicalJSON 将任意结构做结构化 JSON 归一化（键排序、稳定序列化），用于生成缓存键 / 指纹。
// 替代历史两份文件级复制（providers/responses_messages.go 的 canonicalJSON、
// converters/responses_protocol.go 的 canonicalJSONForCacheKey）。二者对真实输入行为一致，
// 本实现即其中的"通用型"版本（略去永不命中的富类型分支）。
// 数值为 NaN/Inf 或非法 json.Number 时返回错误，调用方不得以空串代替指纹。
func CanonicalJSON(v interface{}) (string, error) {
	switch value := v.(type) {
	case nil:
		return "null", nil
	case string:
		return string(MustMarshal(value)), nil
	case bool:
		if value {
			return "true", nil
		}
		return "false", nil
	case float64, float32, int, int64, int32, uint, uint64, uint32, json.Number:
		data, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("规范化 JSON 数值失败: %w", err)
		}
		return string(data), nil
	case []interface{}:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			part, err := CanonicalJSON(item)
			if err != nil {
				return "", err
			}
			parts = append(parts, part)
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	case map[string]interface{}:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			part, err := CanonicalJSON(value[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, string(MustMarshal(key))+":"+part)
		}
		return "{" + strings.Join(parts, ",") + "}", nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("编码待归一化的 JSON: %w", err)
		}
		var normalized interface{}
		if err := json.Unmarshal(data, &normalized); err != nil {
			return "", fmt.Errorf("解码待归一化的 JSON: %w", err)
		}
		return CanonicalJSON(normalized)
	}
}
