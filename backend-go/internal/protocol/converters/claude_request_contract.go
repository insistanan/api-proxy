package converters

import (
	"math"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// ValidateClaudeConversion 在降为目标消息之前拒绝不可表达的内容，避免白名单转换悄悄丢字段。
func ValidateClaudeConversion(body []byte, target string) error {
	if !gjson.ValidBytes(body) {
		return contract.Invalid("Messages 请求必须是 JSON 对象")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return contract.Invalid("Messages 请求必须是 JSON 对象")
	}

	var outputConfig, topK, toolChoice, systemVal, messagesVal, toolsVal gjson.Result
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "output_config":
			outputConfig = v
		case "top_k":
			topK = v
		case "tool_choice":
			toolChoice = v
		case "system":
			systemVal = v
		case "messages":
			messagesVal = v
		case "tools":
			toolsVal = v
		}
		return true
	})

	if format := outputConfig.Get("format"); format.Exists() {
		// Responses 的 text.format、Chat 的 response_format 与 Gemini 的 responseJsonSchema 都能承载 JSON Schema。
		if !format.IsObject() {
			return contract.Invalid("output_config.format 必须是对象")
		}
		if target == "gemini" {
			if kind := format.Get("type").String(); kind != "" && kind != "json_schema" {
				return contract.Unsupported("Messages → gemini 不支持 output_config.format 类型 %q", kind)
			}
			if !format.Get("schema").IsObject() {
				return contract.Invalid("output_config.format.schema 必须是 JSON Schema 对象")
			}
		} else if target != "responses" && target != "openai" {
			return contract.Unsupported("Messages → %s 尚不支持 output_config.format", target)
		}
	}
	if topK.Exists() {
		// 只有 Gemini 的 generationConfig.topK 有等价字段。
		if target != "gemini" {
			return contract.Unsupported("Messages → %s 尚不支持 top_k", target)
		}
	}
	if toolChoice.Get("disable_parallel_tool_use").Bool() {
		// Responses / Chat 用 parallel_tool_calls=false 表达；Gemini 无等价开关。
		if target != "responses" && target != "openai" {
			return contract.Unsupported("Messages → %s 无法保证 disable_parallel_tool_use", target)
		}
	}
	if systemVal.IsArray() {
		var sysErr error
		systemVal.ForEach(func(_, block gjson.Result) bool {
			if block.Get("type").String() != "text" {
				sysErr = contract.Unsupported("Messages → %s 尚不支持非文本系统内容", target)
				return false
			}
			return true
		})
		if sysErr != nil {
			return sysErr
		}
	}
	if messagesVal.IsArray() {
		var msgErr error
		messagesVal.ForEach(func(_, message gjson.Result) bool {
			role := message.Get("role").String()
			switch role {
			case "system":
				if err := validateClaudeSystemMessage(message, target); err != nil {
					msgErr = err
					return false
				}
				return true
			case "user", "assistant":
			default:
				msgErr = contract.Invalid("Messages 消息 role 无效: %q", role)
				return false
			}
			content := message.Get("content")
			if err := validateContentBlocks(content, target, true); err != nil {
				msgErr = err
				return false
			}
			if role == "assistant" && target == "responses" && content.IsArray() {
				content.ForEach(func(_, block gjson.Result) bool {
					switch block.Get("type").String() {
					case "image", "image_url", "input_image":
						msgErr = contract.Unsupported("Messages → Responses 无法表示 assistant 图片内容")
						return false
					}
					return true
				})
				if msgErr != nil {
					return false
				}
			}
			return true
		})
		if msgErr != nil {
			return msgErr
		}
	}
	if toolChoice.Exists() && toolChoice.Type != gjson.Null {
		names := make(map[string]bool)
		if toolsVal.IsArray() {
			toolsVal.ForEach(func(_, tool gjson.Result) bool {
				names[tool.Get("name").String()] = true
				return true
			})
		}
		if err := contract.ToolChoice(toolChoice.Value(), names); err != nil {
			return err
		}
	}
	return validateClaudeReasoningRoot(root)
}

func validateClaudeSystemMessage(message gjson.Result, target string) error {
	var checkErr error
	var content gjson.Result
	message.ForEach(func(k, v gjson.Result) bool {
		field := k.String()
		switch field {
		case "role":
		case "content":
			content = v
		default:
			checkErr = contract.Unsupported("Messages → %s 尚不支持 system 消息字段 %q", target, field)
			return false
		}
		return true
	})
	if checkErr != nil {
		return checkErr
	}
	if content.Type == gjson.String {
		return nil
	}
	if !content.IsArray() {
		return contract.Invalid("Messages system 消息的 content 必须是字符串或文本块数组")
	}
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() != "text" {
			checkErr = contract.Unsupported("Messages → %s 尚不支持 system 消息中的内容块 %q", target, block.Get("type").String())
			return false
		}
		if block.Get("text").Type != gjson.String {
			checkErr = contract.Invalid("Messages system 消息的文本块必须包含字符串 text")
			return false
		}
		block.ForEach(func(bk, _ gjson.Result) bool {
			switch bk.String() {
			case "type", "text", "cache_control":
				return true
			default:
				checkErr = contract.Unsupported("Messages → %s 尚不支持 system 文本块字段 %q", target, bk.String())
				return false
			}
		})
		return checkErr == nil
	})
	return checkErr
}

func validateContentBlocks(content gjson.Result, target string, claude bool) error {
	if !content.IsArray() {
		return nil
	}
	var checkErr error
	content.ForEach(func(_, block gjson.Result) bool {
		typ := block.Get("type").String()
		switch typ {
		case "text", "input_text", "output_text", "thinking", "redacted_thinking":
		case "image", "input_image", "image_url":
			image, _ := block.Value().(map[string]interface{})
			if _, ok := visionmedia.ToClaudeImageContentBlock(image); !ok {
				checkErr = contract.Invalid("图片内容缺少有效图片数据或 URL")
				return false
			}
			if target == "gemini" {
				if _, ok := visionmedia.ToGeminiImagePart(image, !claude); !ok {
					checkErr = contract.Unsupported("Messages → Gemini 尚不支持该图片引用，请提供 data URL 或 base64 图片")
					return false
				}
			}
		case "tool_use":
			if !claude {
				checkErr = contract.Unsupported("Responses → %s 不支持内容块 %q", target, typ)
				return false
			}
			if err := contract.RequestToolCall(block.Get("id").String(), block.Get("name").String(), block.Get("input").Raw); err != nil {
				checkErr = err
				return false
			}
		case "tool_result":
			// is_error 由转换器编码进工具结果文本，所有目标协议都能表达。
			resContent := block.Get("content")
			if resContent.IsArray() {
				resContent.ForEach(func(_, result gjson.Result) bool {
					switch result.Get("type").String() {
					case "text":
					case "image", "input_image", "image_url":
						// Responses 的 function_call_output 支持内容数组；Gemini 用 functionResponse.parts 承载内联图片；
						// Chat 的 tool 消息只接受文本，图片改放进紧随其后的 user 消息。
						image, _ := result.Value().(map[string]interface{})
						if _, ok := visionmedia.ToClaudeImageContentBlock(image); !ok {
							checkErr = contract.Invalid("工具结果中的图片缺少有效图片数据或 URL")
							return false
						}
						if target == "openai" {
							if _, ok := visionmedia.ToOpenAIImageContentBlock(image); !ok {
								checkErr = contract.Invalid("工具结果中的图片缺少有效图片数据或 URL")
								return false
							}
						}
						if target == "gemini" {
							if _, ok := visionmedia.ToGeminiImagePart(image, false); !ok {
								checkErr = contract.Unsupported("Messages → Gemini 工具结果图片只支持 data URL 或 base64")
								return false
							}
						}
					default:
						checkErr = contract.Unsupported("Messages → %s 尚不支持工具结果内容块 %q", target, result.Get("type").String())
						return false
					}
					return true
				})
				if checkErr != nil {
					return false
				}
			}
		default:
			checkErr = contract.Unsupported("转换到 %s 尚不支持内容块 %q", target, typ)
			return false
		}
		return true
	})
	return checkErr
}

func ValidateClaudeReasoning(body []byte) error {
	return validateClaudeReasoningRoot(gjson.ParseBytes(body))
}

func validateClaudeReasoningRoot(root gjson.Result) error {
	if effort := root.Get("output_config.effort"); effort.Exists() {
		if effort.Type != gjson.String {
			return contract.Invalid("output_config.effort 必须是字符串")
		}
		if _, err := NormalizeReasoningEffortForConstrainedUpstream(effort.String()); err != nil {
			return contract.Invalid("%v", err)
		}
	}
	thinking := root.Get("thinking")
	if !thinking.Exists() {
		return nil
	}
	if !thinking.IsObject() {
		return contract.Invalid("thinking 必须是对象")
	}
	switch thinking.Get("type").String() {
	case "disabled", "adaptive":
		return nil
	case "enabled":
		budget := thinking.Get("budget_tokens")
		if budget.Type != gjson.Number || budget.Float() < 1024 || budget.Float() != math.Trunc(budget.Float()) {
			return contract.Invalid("thinking.budget_tokens 必须是至少 1024 的整数")
		}
		if maximum := root.Get("max_tokens").Int(); maximum > 0 && budget.Int() >= maximum {
			return contract.Invalid("thinking.budget_tokens 必须小于 max_tokens")
		}
		return nil
	default:
		return contract.Invalid("thinking.type 无效: %q", thinking.Get("type").String())
	}
}
