package bodyfilter

import (
	"bytes"
	"encoding/json"
	"insistanan/api-proxy/internal/protocol/codec"
	"strings"
)

// FilterPrivateParams 递归过滤 JSON 请求体中所有以下划线 `_` 开头的内部私有字段，
// 同时保护 JSON Schema 中的定义字段名（properties / patternProperties / definitions / $defs）。
func FilterPrivateParams(requestBodyBytes []byte) ([]byte, bool, []string) {
	return FilterPrivateParamsWithWhitelist(requestBodyBytes, nil)
}

// mayContainPrivateKey 精确预检 JSON 字节中是否可能存在以 '_' 开头的对象键（含 \u005f / \u005F 转义）。
// 只有在引号后紧跟 '_' 或 '\u005f'/'\u005F'，且闭合引号后跳过空白紧跟 ':' 时才返回 true，
// 避免普通 CJK '\uXXXX' 转义或字符串值里的 '"_foo"' 触发整包 JSON 反序列化。
func mayContainPrivateKey(data []byte) bool {
	n := len(data)
	for i := 0; i < n; i++ {
		if data[i] != '"' {
			continue
		}
		j := i + 1
		if j >= n {
			return false
		}
		var scanStart int
		if data[j] == '_' {
			scanStart = j + 1
		} else if data[j] == '\\' && j+5 < n && data[j+1] == 'u' &&
			data[j+2] == '0' && data[j+3] == '0' && data[j+4] == '5' &&
			(data[j+5] == 'f' || data[j+5] == 'F') {
			scanStart = j + 6
		} else {
			continue
		}
		// 找到当前键的闭合引号，并检查其后是否紧跟冒号（JSON 对象键特征）。
		k := scanStart
		for k < n {
			c := data[k]
			if c == '\\' {
				k += 2
				continue
			}
			if c == '"' {
				k++
				for k < n && (data[k] == ' ' || data[k] == '\t' || data[k] == '\r' || data[k] == '\n') {
					k++
				}
				if k < n && data[k] == ':' {
					return true
				}
				break
			}
			k++
		}
	}
	return false
}

// FilterPrivateParamsWithWhitelist 过滤私有参数（支持白名单）。
func FilterPrivateParamsWithWhitelist(requestBodyBytes []byte, whitelist []string) ([]byte, bool, []string) {
	if len(requestBodyBytes) == 0 {
		return requestBodyBytes, false, nil
	}
	// 无以下划线开头（或 \u005f 转义）的对象键时，跳过整包解码与递归遍历。
	if !mayContainPrivateKey(requestBodyBytes) {
		return requestBodyBytes, false, nil
	}

	var payload interface{}
	decoder := json.NewDecoder(bytes.NewReader(requestBodyBytes))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return requestBodyBytes, false, nil
	}

	whitelistSet := make(map[string]bool, len(whitelist))
	for _, key := range whitelist {
		whitelistSet[key] = true
	}

	var removedKeys []string
	// 解析得到的树只归过滤器所有，原地修改不会影响原始请求字节。
	filterRecursive(payload, false, &removedKeys, whitelistSet)
	if len(removedKeys) == 0 {
		return requestBodyBytes, false, nil
	}

	filteredBytes, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return requestBodyBytes, false, nil
	}

	return filteredBytes, true, removedKeys
}

func isSchemaNameMapKey(key string) bool {
	return key == "properties" || key == "patternProperties" || key == "definitions" || key == "$defs"
}

func filterRecursive(
	value interface{},
	isSchemaNameMap bool,
	removedKeys *[]string,
	whitelist map[string]bool,
) {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, val := range typed {
			// 字段以 _ 开头，不在白名单且当前不是 JSON Schema 属性名称字典
			if strings.HasPrefix(key, "_") && !whitelist[key] && !isSchemaNameMap {
				*removedKeys = append(*removedKeys, key)
				delete(typed, key)
				continue
			}
			filterRecursive(val, isSchemaNameMapKey(key), removedKeys, whitelist)
		}
	case []interface{}:
		for _, item := range typed {
			filterRecursive(item, isSchemaNameMap, removedKeys, whitelist)
		}
	}
}
