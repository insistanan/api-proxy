package contract

import (
	"fmt"

	"github.com/tidwall/gjson"
)

// ResponseContent 校验跨协议转换实际读取的内容块。原生透传不调用，扩展字段仍保留。
// 请求选项不能保证上游输出一定可表达，因此普通响应和每个流式载荷都需要检查。
func ResponseContent(protocol string, body []byte) error {
	return ResponseContentResult(protocol, gjson.ParseBytes(body))
}

// ResponseContentResult 对调用方已解析的 gjson 根节点执行跨协议内容块校验，避免重复解析。
func ResponseContentResult(protocol string, root gjson.Result) error {
	switch protocol {
	case "gemini":
		var checkErr error
		root.Get("candidates").ForEach(func(_, candidate gjson.Result) bool {
			candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
				if !part.IsObject() {
					checkErr = fmt.Errorf("Gemini 响应 part 必须是对象")
					return false
				}
				var call gjson.Result
				part.ForEach(func(k, v gjson.Result) bool {
					switch k.String() {
					case "text", "thought", "thoughtSignature", "thought_signature":
					case "functionCall":
						call = v
					default:
						checkErr = Unsupported("跨协议响应无法表示 Gemini part 字段 %q", k.String())
						return false
					}
					return true
				})
				if checkErr != nil {
					return false
				}
				if call.Exists() {
					name := call.Get("name").String()
					if name == "" {
						checkErr = fmt.Errorf("Gemini 响应工具缺少名称")
						return false
					}
					if err := ValidateArguments(call.Get("args").Raw, name); err != nil {
						checkErr = err
						return false
					}
					if call.Get("partialArgs").Exists() || call.Get("willContinue").Bool() {
						checkErr = Unsupported("跨协议响应尚不支持 Gemini 增量 functionCall")
						return false
					}
				}
				return true
			})
			return checkErr == nil
		})
		return checkErr
	case "claude":
		if root.Get("type").String() == "content_block_start" {
			blockType := root.Get("content_block.type").String()
			switch blockType {
			case "text", "thinking", "redacted_thinking", "tool_use":
				return nil
			default:
				return Unsupported("跨协议响应无法表示 Claude 内容块 %q", blockType)
			}
		}
		var checkErr error
		root.Get("content").ForEach(func(_, block gjson.Result) bool {
			blockType := block.Get("type").String()
			switch blockType {
			case "text", "thinking", "redacted_thinking", "tool_use":
				return true
			default:
				checkErr = Unsupported("跨协议响应无法表示 Claude 内容块 %q", blockType)
				return false
			}
		})
		return checkErr
	case "openai":
		var checkErr error
		root.Get("choices").ForEach(func(_, choice gjson.Result) bool {
			message := choice.Get("message")
			if !message.Exists() {
				message = choice.Get("delta")
			}
			if !message.IsObject() {
				return true
			}
			message.ForEach(func(k, value gjson.Result) bool {
				switch k.String() {
				case "content":
					if value.Type != gjson.Null && value.Type != gjson.String {
						checkErr = Unsupported("跨协议响应尚不支持 Chat 非文本 content")
						return false
					}
				case "audio", "images", "function_call", "refusal":
					if value.Type != gjson.Null && (value.Type != gjson.String || value.String() != "") {
						checkErr = Unsupported("跨协议响应尚不支持 Chat %s", k.String())
						return false
					}
				}
				return true
			})
			return checkErr == nil
		})
		return checkErr
	case "responses":
		checkItem := func(item gjson.Result) error {
			switch item.Get("type").String() {
			case "reasoning", "function_call", "custom_tool_call":
				return nil
			case "message":
				var blockErr error
				item.Get("content").ForEach(func(_, block gjson.Result) bool {
					switch block.Get("type").String() {
					case "text", "input_text", "output_text", "refusal":
						return true
					default:
						blockErr = Unsupported("Messages 无法表示 Responses 内容块 %q", block.Get("type").String())
						return false
					}
				})
				return blockErr
			default:
				return Unsupported("Messages 无法表示 Responses 输出条目 %q", item.Get("type").String())
			}
		}
		output := root.Get("output")
		if resp := root.Get("response"); resp.Exists() {
			output = resp.Get("output")
		}
		var checkErr error
		if output.IsArray() {
			output.ForEach(func(_, item gjson.Result) bool {
				if err := checkItem(item); err != nil {
					checkErr = err
					return false
				}
				return true
			})
			if checkErr != nil {
				return checkErr
			}
		}
		if item := root.Get("item"); item.IsObject() {
			if err := checkItem(item); err != nil {
				return err
			}
		}
	}
	return nil
}
