package mcpsync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// decodeJSONObject 解析 JSON 对象；只有不存在（nil）视为空对象，损坏文件明确报错。
func decodeJSONObject(raw []byte) (map[string]any, error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("JSON 格式无效: %w", err)
	}
	if root == nil {
		return nil, fmt.Errorf("顶层必须是 JSON 对象")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("JSON 对象后存在多余内容")
	}
	return root, nil
}

// marshalJSON 以两空格缩进输出，并保留 <、>、& 原样（URL 中常见，避免被转义成 < 等形式）。
func marshalJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("序列化 JSON 失败: %w", err)
	}
	return buffer.Bytes(), nil
}

// objectField 读取对象字段。字段不存在返回 nil；字段存在但不是对象时返回错误，避免覆盖用户数据。
func objectField(root map[string]any, key string) (map[string]any, error) {
	raw, exists := root[key]
	if !exists {
		return nil, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s 不是 JSON 对象", key)
	}
	return object, nil
}

// configEntries 读取条目表。field 支持点路径（如 mcp.servers），
// 用于同一客户端不同代际配置的嵌套结构。
func configEntries(root map[string]any, field string) (map[string]any, error) {
	parent, child, nested := strings.Cut(field, ".")
	if !nested {
		return objectField(root, field)
	}
	object, err := objectField(root, parent)
	if err != nil || object == nil {
		return nil, err
	}
	return objectField(object, child)
}

// editJSONEntries keeps unrelated keys in both flat and nested client configs.
func editJSONEntries(root map[string]any, field string, edit func(map[string]any) bool) ([]byte, bool, error) {
	outer, inner, nested := strings.Cut(field, ".")
	container, key := root, outer
	if nested {
		var err error
		container, err = objectField(root, outer)
		if err != nil {
			return nil, false, err
		}
		if container == nil {
			container = map[string]any{}
		}
		key = inner
	}
	entries, err := objectField(container, key)
	if err != nil {
		return nil, false, err
	}
	if entries == nil {
		entries = map[string]any{}
	}
	if !edit(entries) {
		return nil, false, nil
	}
	putEntryObject(container, key, entries)
	if nested {
		putEntryObject(root, outer, container)
	}
	data, err := marshalJSON(root)
	return data, true, err
}

func putEntryObject(root map[string]any, key string, entries map[string]any) {
	if len(entries) == 0 {
		delete(root, key)
	} else {
		root[key] = entries
	}
}

// anyStringMap 把字符串 map 转为 JSON 解码后的同构结构，便于与磁盘内容做 reflect.DeepEqual 比较。
func anyStringMap(values map[string]string) map[string]any {
	result := make(map[string]any, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

// anyStringList 与 anyStringMap 同理，输出 []any 而不是 []string。
func anyStringList(values []string) []any {
	result := make([]any, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

// applyManagedEntries 把托管名称对应的条目写入 entries（JSON 对象的字段表）。
// 启用的条目按 build 生成后比较写入；未启用但仍存在的托管条目被删除。返回是否有实际变化。
func applyManagedEntries(entries map[string]any, desired map[string]Server, managed map[string]struct{}, agent AgentKey, build func(Server) map[string]any) bool {
	changed := false
	for name := range managed {
		server, enabled := desired[name]
		_, exists := entries[name]
		if !enabled {
			if exists {
				delete(entries, name)
				changed = true
			}
			continue
		}
		current, _ := entries[name].(map[string]any)
		if existing, enabled, err := decodeEntry(name, current, agent); err == nil && enabled && sameConfig(existing, server) {
			continue
		}
		entry := mergeEntry(current, server, agent, build)
		if !exists || !reflect.DeepEqual(entries[name], entry) {
			entries[name] = entry
			changed = true
		}
	}
	return changed
}

// sortedKeys 返回 map 的键的稳定顺序，保证每次生成的内容一致，避免无意义的写入。
func sortedKeys[V any](values map[string]V) []string {
	return slices.Sorted(maps.Keys(values))
}
