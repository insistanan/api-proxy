package codec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/tidwall/gjson"
)

type rawObjectField struct {
	name   string
	rawKey string
	value  gjson.Result
}

type rawObjectPatch struct {
	deleted bool
	raw     []byte
}

// RawObjectEditor 对 JSON 顶层对象做单次索引与延迟改写：
// 只验证和扫描顶层一次，未修改的大字段（messages、tools、input、contents 等）保持原始字节零反序列化，
// 若没有任何实质修改则 Bytes() 直接零拷贝返回原切片。
type RawObjectEditor struct {
	body      []byte
	fields    []rawObjectField
	lastIndex map[string]int
	patches   map[string]rawObjectPatch
	dirty     bool
}

// ParseRawObject 校验并索引 JSON 顶层对象。非合法 JSON 对象时返回错误。
func ParseRawObject(body []byte) (*RawObjectEditor, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("请求体不是有效 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return NewRawObjectEditorFromRoot(body, root), nil
}

// NewRawObjectEditorFromRoot 复用调用方已验证过的 gjson 对象根节点构造编辑器，避免二次扫描。
func NewRawObjectEditorFromRoot(body []byte, root gjson.Result) *RawObjectEditor {
	editor := &RawObjectEditor{
		body:      body,
		fields:    make([]rawObjectField, 0, 12),
		lastIndex: make(map[string]int, 12),
	}
	root.ForEach(func(key, value gjson.Result) bool {
		idx := len(editor.fields)
		name := key.String()
		editor.fields = append(editor.fields, rawObjectField{
			name:   name,
			rawKey: key.Raw,
			value:  value,
		})
		editor.lastIndex[name] = idx
		return true
	})
	return editor
}

// Get 返回顶层字段当前生效值（同名重复键以最后出现为准，与 encoding/json 一致）。
func (e *RawObjectEditor) Get(name string) (gjson.Result, bool) {
	if e.patches != nil {
		if patch, ok := e.patches[name]; ok {
			if patch.deleted {
				return gjson.Result{}, false
			}
			return gjson.ParseBytes(patch.raw), true
		}
	}
	idx, ok := e.lastIndex[name]
	if !ok {
		return gjson.Result{}, false
	}
	return e.fields[idx].value, true
}

// GetRaw 返回顶层字段当前生效的原始 JSON 字节片段。
func (e *RawObjectEditor) GetRaw(name string) ([]byte, bool) {
	if e.patches != nil {
		if patch, ok := e.patches[name]; ok {
			if patch.deleted {
				return nil, false
			}
			return patch.raw, true
		}
	}
	idx, ok := e.lastIndex[name]
	if !ok {
		return nil, false
	}
	return []byte(e.fields[idx].value.Raw), true
}

// Has 判断顶层字段当前是否存在。
func (e *RawObjectEditor) Has(name string) bool {
	if e.patches != nil {
		if patch, ok := e.patches[name]; ok {
			return !patch.deleted
		}
	}
	_, ok := e.lastIndex[name]
	return ok
}

// SetRaw 设置顶层字段的原始 JSON 值（调用方须保证 raw 为合法 JSON 值）。
func (e *RawObjectEditor) SetRaw(name string, raw []byte) {
	if e.patches == nil {
		e.patches = make(map[string]rawObjectPatch, 4)
	}
	e.patches[name] = rawObjectPatch{raw: raw}
	e.dirty = true
}

// SetString 设置顶层字符串字段（采用无 HTML 转义编码）。
func (e *RawObjectEditor) SetString(name, value string) {
	encoded, err := MarshalJSONNoEscape(value)
	if err != nil {
		encoded = MustMarshal(value)
	}
	e.SetRaw(name, encoded)
}

// Delete 删除顶层字段；字段本来不存在时不标记脏状态。
func (e *RawObjectEditor) Delete(name string) {
	_, inOrig := e.lastIndex[name]
	if !inOrig {
		if e.patches != nil {
			delete(e.patches, name)
		}
		return
	}
	if e.patches == nil {
		e.patches = make(map[string]rawObjectPatch, 4)
	}
	e.patches[name] = rawObjectPatch{deleted: true}
	e.dirty = true
}

// Modified 返回是否存在尚未落地的修改。
func (e *RawObjectEditor) Modified() bool {
	return e.dirty
}

// Bytes 输出最终 JSON 字节。若未发生实质改动则零拷贝返回原始切片。
func (e *RawObjectEditor) Bytes() []byte {
	if !e.dirty || len(e.patches) == 0 {
		return e.body
	}
	var out bytes.Buffer
	out.Grow(len(e.body) + 128)
	out.WriteByte('{')
	first := true
	seenPatched := make(map[string]struct{}, len(e.patches))

	for idx, field := range e.fields {
		if patch, patched := e.patches[field.name]; patched {
			seenPatched[field.name] = struct{}{}
			if patch.deleted || idx != e.lastIndex[field.name] {
				continue
			}
			if !first {
				out.WriteByte(',')
			}
			first = false
			out.WriteString(field.rawKey)
			out.WriteByte(':')
			out.Write(patch.raw)
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.WriteString(field.rawKey)
		out.WriteByte(':')
		out.WriteString(field.value.Raw)
	}

	if len(seenPatched) < len(e.patches) {
		addedKeys := make([]string, 0, len(e.patches)-len(seenPatched))
		for key, patch := range e.patches {
			if patch.deleted {
				continue
			}
			if _, ok := seenPatched[key]; !ok {
				addedKeys = append(addedKeys, key)
			}
		}
		sort.Strings(addedKeys)
		for _, key := range addedKeys {
			encodedKey, err := json.Marshal(key)
			if err != nil {
				continue
			}
			if !first {
				out.WriteByte(',')
			}
			first = false
			out.Write(encodedKey)
			out.WriteByte(':')
			out.Write(e.patches[key].raw)
		}
	}

	out.WriteByte('}')
	return out.Bytes()
}

// IsEmptyJSONObject 零分配判断 gjson 对象是否为空对象 {}。
func IsEmptyJSONObject(value gjson.Result) bool {
	if !value.IsObject() {
		return false
	}
	empty := true
	value.ForEach(func(_, _ gjson.Result) bool {
		empty = false
		return false
	})
	return empty
}
