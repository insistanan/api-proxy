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

// FilterPrivateParamsWithWhitelist 过滤私有参数（支持白名单）。
func FilterPrivateParamsWithWhitelist(requestBodyBytes []byte, whitelist []string) ([]byte, bool, []string) {
	if len(requestBodyBytes) == 0 {
		return requestBodyBytes, false, nil
	}
	// 无以下划线开头或 Unicode 转义的键时，跳过整包解码与递归遍历。
	if !bytes.Contains(requestBodyBytes, []byte(`"_`)) &&
		!bytes.Contains(requestBodyBytes, []byte(`"\u`)) &&
		!bytes.Contains(requestBodyBytes, []byte(`"\U`)) {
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
