// Package contract 定义各协议转换边界共用的校验，不执行降级或注入默认业务值。
package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

func Unsupported(format string, args ...any) error {
	return &types.UnsupportedProtocolError{Err: fmt.Errorf(format, args...)}
}

func Invalid(format string, args ...any) error {
	return &types.InvalidRequestError{Err: fmt.Errorf(format, args...)}
}

// FirstArrayItem 返回首项与项数（计数封顶 2，用于区分空、单项和多项）。
// 与既有 ForEach 扫描一致：缺失或 null 返回零值与 0。
func FirstArrayItem(array gjson.Result) (first gjson.Result, count int) {
	array.ForEach(func(_, item gjson.Result) bool {
		if count == 0 {
			first = item
		}
		count++
		return count < 2
	})
	return first, count
}

// InvalidRequest 把非协议能力限制的错误标为入站请求无效；已有标记与不支持协议保持不变。
func InvalidRequest(err error) error {
	if err == nil || types.IsUnsupportedProtocol(err) {
		return err
	}
	var invalid *types.InvalidRequestError
	if errors.As(err, &invalid) {
		return err
	}
	return &types.InvalidRequestError{Err: err}
}

// Arguments 区分合法空对象和缺失、损坏、数组或标量参数。
func Arguments(raw, callID string) (map[string]interface{}, error) {
	data := []byte(raw)
	if !json.Valid(data) {
		return nil, fmt.Errorf("工具 %s 的参数不是有效 JSON 对象", callID)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value map[string]interface{}
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("工具 %s 的参数不是有效 JSON 对象: %w", callID, err)
	}
	if value == nil {
		return nil, fmt.Errorf("工具 %s 的参数不能为 null", callID)
	}
	return value, nil
}

// ValidateArguments 校验工具参数是否为有效 JSON 对象（非 null/数组/标量），不构造中间 map。
func ValidateArguments(raw, callID string) error {
	if !gjson.Valid(raw) {
		return fmt.Errorf("工具 %s 的参数不是有效 JSON 对象", callID)
	}
	parsed := gjson.Parse(raw)
	if parsed.Type == gjson.Null {
		return fmt.Errorf("工具 %s 的参数不能为 null", callID)
	}
	if !parsed.IsObject() {
		return fmt.Errorf("工具 %s 的参数不是有效 JSON 对象", callID)
	}
	return nil
}

// ToolCallID 优先返回显式 call_id；缺失时按调用方给定的协议前缀顺序还原调用 ID。
func ToolCallID(callID, itemID string, prefixes ...string) string {
	if callID != "" {
		return callID
	}
	if len(prefixes) == 0 {
		prefixes = []string{"fc_", "ctc_"}
	}
	for _, prefix := range prefixes {
		if trimmed := strings.TrimPrefix(itemID, prefix); trimmed != itemID {
			return trimmed
		}
	}
	return itemID
}

func RequestToolCall(callID, name, raw string) error {
	if strings.TrimSpace(callID) == "" || strings.TrimSpace(name) == "" {
		return Invalid("历史工具调用必须包含调用 ID 和名称")
	}
	if err := ValidateArguments(raw, callID); err != nil {
		return Invalid("历史工具调用无效: %w", err)
	}
	return nil
}

// StreamArguments 接受空初始对象加 JSON 分片，或只有完整初始参数。
// 两份非空参数没有确定的合并语义，不能悄悄用分片覆盖初始输入。
func StreamArguments(initial, delta, callID string) (string, error) {
	if delta == "" {
		return initial, nil
	}
	if initial != "" {
		value, err := Arguments(initial, callID)
		if err != nil {
			return "", err
		}
		if len(value) > 0 {
			return "", fmt.Errorf("工具 %s 同时包含非空初始参数和增量参数，无法确定合并语义", callID)
		}
	}
	return delta, nil
}

// ToolCallBuffer 保存到达顺序不固定的工具身份和参数；交付前由目标协议校验。
type ToolCallBuffer struct {
	CallID    string
	Name      string
	Arguments strings.Builder
}

func (c *ToolCallBuffer) SetIdentity(id, name string) {
	if id != "" {
		c.CallID = id
	}
	if name != "" {
		c.Name = name
	}
}

func (c *ToolCallBuffer) SetArguments(arguments string) {
	if arguments != "" && arguments != c.Arguments.String() {
		c.Arguments.Reset()
		c.Arguments.WriteString(arguments)
	}
}

// Chat 允许工具名和参数跨多个 chunk 分片。
func (c *ToolCallBuffer) AppendChatFragments(name, arguments string) {
	c.Name += name
	c.Arguments.WriteString(arguments)
}
