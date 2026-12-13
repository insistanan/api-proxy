package contract

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// CompactionRequest 区分原生控制、自动策略与历史重放。
type CompactionRequest struct {
	Kind     string
	Evidence string
}

func (r CompactionRequest) Native() bool {
	return r.Kind == "native" || r.Kind == "automatic" || r.Kind == "history"
}

// DetectCompaction 只检查协议位置；工具数据和用户文本中的同名字段不是控制信号。
func DetectCompaction(protocol, path string, body []byte) (CompactionRequest, error) {
	if !gjson.ValidBytes(body) {
		return CompactionRequest{}, fmt.Errorf("解析请求体 JSON 失败")
	}
	root := gjson.ParseBytes(body)
	if root.Type == gjson.Null {
		return CompactionRequest{}, nil
	}
	if !root.IsObject() {
		return CompactionRequest{}, fmt.Errorf("请求体必须是 JSON 对象")
	}

	var compactionVal, contextMgmtVal, inputVal, messagesVal gjson.Result
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "compaction":
			compactionVal = v
		case "context_management":
			contextMgmtVal = v
		case "input":
			inputVal = v
		case "messages":
			messagesVal = v
		}
		return true
	})

	r := CompactionRequest{}
	if protocol == "responses" && strings.HasSuffix(strings.TrimRight(path, "/"), "/responses/compact") {
		r.Kind, r.Evidence = "native", "responses/compact"
	}
	if protocol == "messages" && compactionVal.IsObject() && compactionVal.Get("type").String() == "summarize" {
		r.Kind, r.Evidence = "native", "compaction:summarize"
	}
	if r.Kind == "" && hasCompactionPolicyGJSON(contextMgmtVal) {
		r.Kind, r.Evidence = "automatic", "context_management"
	}

	inspectItem := func(item gjson.Result) error {
		if item.Type == gjson.Null {
			return nil
		}
		if !item.IsObject() {
			return fmt.Errorf("解析 input 失败: 条目必须是 JSON 对象")
		}
		typeVal := item.Get("type")
		if !typeVal.Exists() || typeVal.Type == gjson.Null {
			return nil
		}
		if typeVal.Type != gjson.String {
			return fmt.Errorf("解析 item type 失败: type 必须是字符串")
		}
		typ := typeVal.String()
		if typ == "compaction_trigger" && protocol == "responses" {
			r.Kind, r.Evidence = "native", "compaction_trigger"
		}
		if r.Kind == "" && (typ == "compaction" || typ == "compaction_summary") {
			r.Kind, r.Evidence = "history", typ
		}
		return nil
	}

	var inspectErr error
	if protocol == "responses" {
		// 字符串形式的 input 是合法的纯文本输入，不含压缩控制项。
		if inputVal.Exists() && inputVal.Type != gjson.Null && inputVal.Type != gjson.String {
			if !inputVal.IsArray() {
				return CompactionRequest{}, fmt.Errorf("解析 input 失败: input 必须是字符串或数组")
			}
			inputVal.ForEach(func(_, item gjson.Result) bool {
				if err := inspectItem(item); err != nil {
					inspectErr = err
					return false
				}
				return true
			})
			if inspectErr != nil {
				return CompactionRequest{}, inspectErr
			}
		}
	} else if messagesVal.Exists() && messagesVal.Type != gjson.Null {
		if !messagesVal.IsArray() {
			return CompactionRequest{}, fmt.Errorf("解析 messages 失败: messages 必须是数组")
		}
		messagesVal.ForEach(func(_, msg gjson.Result) bool {
			if msg.Type == gjson.Null {
				return true
			}
			if !msg.IsObject() {
				inspectErr = fmt.Errorf("解析 messages 失败: 消息必须是对象")
				return false
			}
			content := msg.Get("content")
			if !content.IsArray() {
				return true
			}
			// 仅当 content 数组全为对象/null 时检查块类型，与原 json.Unmarshal(message.Content, &blocks) == nil 保持一致。
			allObjects := true
			content.ForEach(func(_, block gjson.Result) bool {
				if !block.IsObject() && block.Type != gjson.Null {
					allObjects = false
					return false
				}
				return true
			})
			if !allObjects {
				return true
			}
			content.ForEach(func(_, block gjson.Result) bool {
				if err := inspectItem(block); err != nil {
					inspectErr = err
					return false
				}
				return true
			})
			return inspectErr == nil
		})
		if inspectErr != nil {
			return CompactionRequest{}, inspectErr
		}
	}
	return r, nil
}

func hasCompactionPolicyGJSON(val gjson.Result) bool {
	if !val.Exists() {
		return false
	}
	var list gjson.Result
	if val.IsArray() {
		list = val
	} else if val.IsObject() {
		list = val.Get("edits")
		if !list.IsArray() {
			return false
		}
	} else {
		return false
	}
	matched := false
	list.ForEach(func(_, policy gjson.Result) bool {
		if !policy.IsObject() {
			return true
		}
		typ := policy.Get("type").String()
		if typ == "compaction" || strings.HasPrefix(typ, "compact_") {
			matched = true
			return false
		}
		return true
	})
	return matched
}
