package converters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// 渠道只改参数，历史与工具定义保持原始 JSON；多次修改先落在小字段上，最后拼接一次正文。
type channelRequestEditor struct {
	body    []byte
	root    gjson.Result
	patches map[string][]byte // nil 表示删除顶层字段
}

func newChannelRequestEditor(body []byte) (*channelRequestEditor, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("渠道参数覆盖需要有效的 JSON 请求对象")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil, fmt.Errorf("渠道参数覆盖需要有效的 JSON 请求对象")
	}
	return &channelRequestEditor{body: body, root: root, patches: make(map[string][]byte)}, nil
}

func (e *channelRequestEditor) field(name string) gjson.Result {
	if raw, changed := e.patches[name]; changed {
		if raw == nil {
			return gjson.Result{}
		}
		return gjson.ParseBytes(raw)
	}
	var result gjson.Result
	e.root.ForEach(func(key, value gjson.Result) bool {
		if key.String() == name {
			result = value
			return false
		}
		return true
	})
	return result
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
		e.patches[name] = nil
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
		e.patches[name] = raw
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
	small.WriteByte('{')
	current := e.field(name)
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
	gjson.ParseBytes(updated).ForEach(func(key, value gjson.Result) bool {
		if key.String() == name {
			raw = []byte(value.Raw)
			return false
		}
		return true
	})
	e.patches[name] = raw
	return nil
}

func (e *channelRequestEditor) bytes() ([]byte, error) {
	if len(e.patches) == 0 {
		return e.body, nil
	}
	var result bytes.Buffer
	result.Grow(len(e.body) + 128)
	result.WriteByte('{')
	written := false
	seen := make(map[string]bool, len(e.patches))
	writeField := func(key string, raw []byte) {
		if raw == nil {
			return
		}
		if written {
			result.WriteByte(',')
		}
		written = true
		result.WriteString(key)
		result.WriteByte(':')
		result.Write(raw)
	}
	e.root.ForEach(func(key, value gjson.Result) bool {
		if raw, changed := e.patches[key.String()]; changed {
			seen[key.String()] = true
			writeField(key.Raw, raw)
		} else {
			if written {
				result.WriteByte(',')
			}
			written = true
			result.WriteString(key.Raw)
			result.WriteByte(':')
			result.WriteString(value.Raw)
		}
		return true
	})
	added := make([]string, 0, len(e.patches))
	for name, raw := range e.patches {
		if !seen[name] && raw != nil {
			added = append(added, name)
		}
	}
	sort.Strings(added)
	for _, name := range added {
		key, err := json.Marshal(name)
		if err != nil {
			return nil, fmt.Errorf("编码渠道参数名失败: %w", err)
		}
		writeField(string(key), e.patches[name])
	}
	result.WriteByte('}')
	return result.Bytes(), nil
}
