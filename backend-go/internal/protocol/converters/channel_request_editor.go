package converters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/protocol/codec"
)

// 渠道只改参数，历史与工具定义保持原始 JSON；借助 codec.RawObjectEditor 单次索引顶层字段，
// 多次修改只落在小字段上，最后拼接一次正文。
type channelRequestEditor struct {
	editor *codec.RawObjectEditor
}

func newChannelRequestEditor(body []byte) (*channelRequestEditor, error) {
	editor, err := codec.ParseRawObject(body)
	if err != nil {
		return nil, fmt.Errorf("渠道参数覆盖需要有效的 JSON 请求对象")
	}
	return &channelRequestEditor{editor: editor}, nil
}

func (e *channelRequestEditor) field(name string) gjson.Result {
	val, ok := e.editor.Get(name)
	if !ok {
		return gjson.Result{}
	}
	return val
}

func (e *channelRequestEditor) get(path string) gjson.Result {
	name, rest, nested := strings.Cut(path, ".")
	value := e.field(name)
	if nested {
		return value.Get(rest)
	}
	return value
}

func (e *channelRequestEditor) delete(path string) error {
	name, _, nested := strings.Cut(path, ".")
	if !e.get(path).Exists() {
		return nil
	}
	if !nested {
		e.editor.Delete(name)
		return nil
	}
	return e.editField(name, path, nil, true)
}

func (e *channelRequestEditor) set(path string, value any) error {
	name, _, nested := strings.Cut(path, ".")
	name = strings.TrimPrefix(name, ":")
	if !nested {
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("编码渠道参数 %s 失败: %w", path, err)
		}
		e.editor.SetRaw(name, raw)
		return nil
	}
	return e.editField(name, path, value, false)
}

func (e *channelRequestEditor) editField(name, path string, value any, remove bool) error {
	key, err := json.Marshal(name)
	if err != nil {
		return fmt.Errorf("编码渠道参数名失败: %w", err)
	}
	var small bytes.Buffer
	current := e.field(name)
	if current.Exists() {
		small.Grow(len(key) + len(current.Raw) + 3)
	}
	small.WriteByte('{')
	if current.Exists() {
		small.Write(key)
		small.WriteByte(':')
		small.WriteString(current.Raw)
	}
	small.WriteByte('}')
	var updated []byte
	if remove {
		updated, err = sjson.DeleteBytes(small.Bytes(), path)
	} else {
		updated, err = sjson.SetBytes(small.Bytes(), path, value)
	}
	if err != nil {
		return fmt.Errorf("改写渠道参数 %s 失败: %w", path, err)
	}
	var raw []byte
	found := false
	gjson.ParseBytes(updated).ForEach(func(k, v gjson.Result) bool {
		if k.String() == name {
			raw = []byte(v.Raw)
			found = true
			return false
		}
		return true
	})
	if !found {
		e.editor.Delete(name)
		return nil
	}
	e.editor.SetRaw(name, raw)
	return nil
}

func (e *channelRequestEditor) bytes() ([]byte, error) {
	return e.editor.Bytes(), nil
}
