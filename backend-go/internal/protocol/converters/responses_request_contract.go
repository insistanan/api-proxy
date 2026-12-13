package converters

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

func validateResponsesConversion(req *types.ResponsesRequest, sess *types.Session, body []byte, target string) error {
	root := gjson.ParseBytes(body)
	if err := validateSamplingAndBudgetRoot(root, target); err != nil {
		return err
	}
	if textVal := root.Get("text"); textVal.Exists() && textVal.Type != gjson.Null {
		if format, err := parseResponsesTextFormat(textVal.Value()); err != nil {
			return err
		} else if format != nil && target == "claude" {
			if err := format.requireSchema("Responses", target); err != nil {
				return err
			}
		}
	}
	if target == "gemini" && req.ParallelToolCalls != nil && !*req.ParallelToolCalls {
		return contract.Unsupported("Gemini 无法保证 parallel_tool_calls=false")
	}
	var items []types.ResponsesItem
	var err error
	if req.Input != nil {
		items, err = parseResponsesInput(req.Input)
		if err != nil {
			return contract.Invalid("Responses input 无效: %v", err)
		}
		req.Input = items
	}
	if err := validateResponsesItems(sessionResponseItems(sess), target); err != nil {
		return err
	}
	if err := validateResponsesItems(items, target); err != nil {
		return err
	}
	definitions, err := collectResponsesToolDefinitions(req.Tools, items, sessionResponseItems(sess))
	if err != nil {
		return contract.Invalid("Responses 工具定义无效: %v", err)
	}
	if err := validateToolIdentities(definitions, target); err != nil {
		return err
	}
	choice, err := ResponsesToolChoiceToClaude(req.ToolChoice)
	if err != nil {
		return err
	}
	names := make(map[string]bool)
	for name := range buildResponseToolContext(definitions, nil) {
		names[name] = true
	}
	return contract.ToolChoice(choice, names)
}

func validateResponsesItems(items []types.ResponsesItem, target string) error {
	for _, item := range items {
		switch item.Type {
		case "message", "text":
			switch item.Role {
			case "", "user", "assistant", "system", "developer":
			default:
				return contract.Invalid("Responses 消息 role 无效: %q", item.Role)
			}
			if item.Content == nil {
				continue
			}
			if _, isStr := item.Content.(string); isStr {
				continue
			}
			content, err := json.Marshal(item.Content)
			if err != nil {
				return err
			}
			if err := validateContentBlocks(gjson.ParseBytes(content), target, false); err != nil {
				return err
			}
		case "function_call_output", "custom_tool_call_output":
			if item.Content == nil {
				continue
			}
			if _, isStr := item.Content.(string); isStr {
				continue
			}
			raw, err := json.Marshal(item.Content)
			if err != nil {
				return err
			}
			var outputErr error
			parsed := gjson.ParseBytes(raw)
			if parsed.IsArray() {
				parsed.ForEach(func(_, block gjson.Result) bool {
					typ := block.Get("type").String()
					if typ == "" || typ == "text" || typ == "input_text" || typ == "output_text" {
						return true
					}
					// Claude tool_result 与 Gemini functionResponse.parts 能承载图片；Chat 把图片放进紧随其后的 user 消息。
					if !isImageBlockType(typ) {
						outputErr = contract.Unsupported("Responses → %s 尚不支持多模态工具输出 %q", target, typ)
						return false
					}
					image, _ := block.Value().(map[string]interface{})
					if _, ok := visionmedia.ToClaudeImageContentBlock(image); !ok {
						outputErr = contract.Invalid("工具输出中的图片缺少有效图片数据或 URL")
						return false
					}
					if target == "gemini" {
						if _, ok := visionmedia.ToGeminiImagePart(image, false); !ok {
							outputErr = contract.Unsupported("Responses → Gemini 工具输出图片只支持 data URL 或 base64")
							return false
						}
					}
					return true
				})
				if outputErr != nil {
					return outputErr
				}
			}
		case "function_call", "tool_search_call":
			name := item.Name
			if item.Type == "tool_search_call" {
				name = openAIChatToolSearchName
			}
			if err := contract.RequestToolCall(item.CallID, name, item.Arguments); err != nil {
				return err
			}
		case "custom_tool_call":
			if _, ok := item.Content.(string); !ok || item.CallID == "" || item.Name == "" {
				return contract.Invalid("custom_tool_call 必须包含 call_id、name 和字符串 input")
			}
		case "additional_tools", "tool_search_output", "reasoning", "compaction", "tool_call", "tool_result":
		case "web_search_call":
			return contract.Unsupported("%s 无法重放内置 web_search 历史", target)
		default:
			return contract.Unsupported("Responses → %s 不支持 item type %q", target, item.Type)
		}
	}
	return nil
}

func extractResponsesSystem(items []types.ResponsesItem, instructions string) ([]types.ResponsesItem, string, error) {
	filtered := make([]types.ResponsesItem, 0, len(items))
	texts := []string{}
	if instructions != "" {
		texts = append(texts, instructions)
	}
	for _, item := range items {
		if (item.Type == "message" || item.Type == "text") && (item.Role == "system" || item.Role == "developer") {
			if _, isStr := item.Content.(string); !isStr && item.Content != nil {
				raw, err := json.Marshal(item.Content)
				if err != nil {
					return nil, "", err
				}
				parsed := gjson.ParseBytes(raw)
				if parsed.IsArray() {
					var sysErr error
					parsed.ForEach(func(_, block gjson.Result) bool {
						if typ := block.Get("type").String(); typ != "text" && typ != "input_text" && typ != "output_text" {
							sysErr = contract.Unsupported("系统指令不能包含非文本内容块 %q", typ)
							return false
						}
						return true
					})
					if sysErr != nil {
						return nil, "", sysErr
					}
				}
			}
			text := extractTextFromContent(item.Content)
			if text == "" {
				return nil, "", contract.Unsupported("目标系统指令只能接收文本内容")
			}
			texts = append(texts, text)
		} else {
			filtered = append(filtered, item)
		}
	}
	return filtered, strings.Join(texts, "\n\n"), nil
}
