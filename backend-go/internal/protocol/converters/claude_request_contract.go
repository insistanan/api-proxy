package converters

import (
	"math"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// ValidateClaudeConversion 在降为目标消息之前拒绝不可表达的内容，避免白名单转换悄悄丢字段。
func ValidateClaudeConversion(body []byte, target string) error {
	root := gjson.ParseBytes(body)
	if !gjson.ValidBytes(body) || !root.IsObject() {
		return contract.Invalid("Messages 请求必须是 JSON 对象")
	}
	if format := root.Get("output_config.format"); format.Exists() {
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
	if root.Get("top_k").Exists() {
		// 只有 Gemini 的 generationConfig.topK 有等价字段。
		if target != "gemini" {
			return contract.Unsupported("Messages → %s 尚不支持 top_k", target)
		}
	}
	if root.Get("tool_choice.disable_parallel_tool_use").Bool() {
		// Responses / Chat 用 parallel_tool_calls=false 表达；Gemini 无等价开关。
		if target != "responses" && target != "openai" {
			return contract.Unsupported("Messages → %s 无法保证 disable_parallel_tool_use", target)
		}
	}
	for _, block := range arrayContentBlocks(root.Get("system")) {
		if block.Get("type").String() != "text" {
			return contract.Unsupported("Messages → %s 尚不支持非文本系统内容", target)
		}
	}
	for _, message := range root.Get("messages").Array() {
		role := message.Get("role").String()
		switch role {
		case "system":
			if err := validateClaudeSystemMessage(message, target); err != nil {
				return err
			}
			continue
		case "user", "assistant":
		default:
			return contract.Invalid("Messages 消息 role 无效: %q", role)
		}
		if err := validateContentBlocks(message.Get("content"), target, true); err != nil {
			return err
		}
		if role == "assistant" && target == "responses" {
			for _, block := range arrayContentBlocks(message.Get("content")) {
				switch block.Get("type").String() {
				case "image", "image_url", "input_image":
					return contract.Unsupported("Messages → Responses 无法表示 assistant 图片内容")
				}
			}
		}
	}
	names := make(map[string]bool)
	for _, tool := range root.Get("tools").Array() {
		names[tool.Get("name").String()] = true
	}
	if err := contract.ToolChoice(root.Get("tool_choice").Value(), names); err != nil {
		return err
	}
	return ValidateClaudeReasoning(body)
}

func validateClaudeSystemMessage(message gjson.Result, target string) error {
	for field := range message.Map() {
		if field != "role" && field != "content" {
			return contract.Unsupported("Messages → %s 尚不支持 system 消息字段 %q", target, field)
		}
	}
	content := message.Get("content")
	if content.Type == gjson.String {
		return nil
	}
	if !content.IsArray() {
		return contract.Invalid("Messages system 消息的 content 必须是字符串或文本块数组")
	}
	for _, block := range content.Array() {
		if block.Get("type").String() != "text" {
			return contract.Unsupported("Messages → %s 尚不支持 system 消息中的内容块 %q", target, block.Get("type").String())
		}
		if block.Get("text").Type != gjson.String {
			return contract.Invalid("Messages system 消息的文本块必须包含字符串 text")
		}
		for field := range block.Map() {
			switch field {
			case "type", "text", "cache_control":
			default:
				return contract.Unsupported("Messages → %s 尚不支持 system 文本块字段 %q", target, field)
			}
		}
	}
	return nil
}

func validateContentBlocks(content gjson.Result, target string, claude bool) error {
	if !content.IsArray() {
		return nil
	}
	for _, block := range content.Array() {
		typ := block.Get("type").String()
		switch typ {
		case "text", "input_text", "output_text", "thinking", "redacted_thinking":
		case "image", "input_image", "image_url":
			image, _ := block.Value().(map[string]interface{})
			if _, ok := visionmedia.ToClaudeImageContentBlock(image); !ok {
				return contract.Invalid("图片内容缺少有效图片数据或 URL")
			}
			if target == "gemini" {
				if _, ok := visionmedia.ToGeminiImagePart(image, !claude); !ok {
					return contract.Unsupported("Messages → Gemini 尚不支持该图片引用，请提供 data URL 或 base64 图片")
				}
			}
		case "tool_use":
			if !claude {
				return contract.Unsupported("Responses → %s 不支持内容块 %q", target, typ)
			}
			if err := contract.RequestToolCall(block.Get("id").String(), block.Get("name").String(), block.Get("input").Raw); err != nil {
				return err
			}
		case "tool_result":
			// is_error 由转换器编码进工具结果文本，所有目标协议都能表达。
			for _, result := range arrayContentBlocks(block.Get("content")) {
				switch result.Get("type").String() {
				case "text":
				case "image", "input_image", "image_url":
					// Responses 的 function_call_output 支持内容数组；Gemini 用 functionResponse.parts 承载内联图片；
					// Chat 的 tool 消息只接受文本，图片改放进紧随其后的 user 消息。
					image, _ := result.Value().(map[string]interface{})
					if _, ok := visionmedia.ToClaudeImageContentBlock(image); !ok {
						return contract.Invalid("工具结果中的图片缺少有效图片数据或 URL")
					}
					if target == "openai" {
						if _, ok := visionmedia.ToOpenAIImageContentBlock(image); !ok {
							return contract.Invalid("工具结果中的图片缺少有效图片数据或 URL")
						}
					}
					if target == "gemini" {
						if _, ok := visionmedia.ToGeminiImagePart(image, false); !ok {
							return contract.Unsupported("Messages → Gemini 工具结果图片只支持 data URL 或 base64")
						}
					}
				default:
					return contract.Unsupported("Messages → %s 尚不支持工具结果内容块 %q", target, result.Get("type").String())
				}
			}
		default:
			return contract.Unsupported("转换到 %s 尚不支持内容块 %q", target, typ)
		}
	}
	return nil
}

func ValidateClaudeReasoning(body []byte) error {
	root := gjson.ParseBytes(body)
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

// 字符串工具结果本身是合法文本，不能按单个内容块解读。
func arrayContentBlocks(content gjson.Result) []gjson.Result {
	if !content.IsArray() {
		return nil
	}
	return content.Array()
}
