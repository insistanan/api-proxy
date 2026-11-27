package codec

import (
	"bytes"
	"encoding/json"
)

// JSON 解码后的值统一为 interface{}，协议转换与请求改写里大量连续类型断言。
// 这里提供一组带 ok 的取值 helper，把断言与嵌套取值收敛到一处，
// 让调用方按“字段存在且类型正确”分支，而不是层层 if 缩进。

// DecodeJSONObject 把字节解码为 JSON 对象，并用 UseNumber 保留数字原始文本，
// 避免改写请求体时把整数变成浮点。解析失败或顶层不是对象时返回 false。
func DecodeJSONObject(data []byte) (map[string]interface{}, bool) {
	if len(data) == 0 {
		return nil, false
	}
	var payload map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, false
	}
	return payload, true
}

// AsMap 把 JSON 对象安全断言为 map；类型不符时返回 false。
func AsMap(value interface{}) (map[string]interface{}, bool) {
	if value == nil {
		return nil, false
	}
	m, ok := value.(map[string]interface{})
	return m, ok
}

// AsSlice 把 JSON 数组安全断言为 []interface{}；类型不符时返回 false。
func AsSlice(value interface{}) ([]interface{}, bool) {
	if value == nil {
		return nil, false
	}
	s, ok := value.([]interface{})
	return s, ok
}

// AsString 把 JSON 字符串安全断言为 string；类型不符时返回 false。
func AsString(value interface{}) (string, bool) {
	s, ok := value.(string)
	return s, ok
}

// MapField 读取对象的子对象字段；字段缺失或类型不符时返回 false。
func MapField(object map[string]interface{}, key string) (map[string]interface{}, bool) {
	if object == nil {
		return nil, false
	}
	return AsMap(object[key])
}

// SliceField 读取对象的数组字段；字段缺失或类型不符时返回 false。
func SliceField(object map[string]interface{}, key string) ([]interface{}, bool) {
	if object == nil {
		return nil, false
	}
	return AsSlice(object[key])
}

// StringField 读取对象的字符串字段；字段缺失或类型不符时返回 false。
func StringField(object map[string]interface{}, key string) (string, bool) {
	if object == nil {
		return "", false
	}
	return AsString(object[key])
}

// BoolField 读取对象的布尔字段；字段缺失或类型不符时返回 false。
func BoolField(object map[string]interface{}, key string) (bool, bool) {
	if object == nil {
		return false, false
	}
	value, ok := object[key].(bool)
	return value, ok
}
