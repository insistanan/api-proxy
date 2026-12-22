// Chat → Responses 非流式转换与工具输出构造。
package converters

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

func classifyChatToolCall(name string, callID string, arguments string, toolContext map[string]customToolSpec) (string, string, string, string, string, interface{}) {
	item := restoreResponseToolIdentity(types.ResponsesItem{Type: "function_call", Name: name}, toolContext)
	var argumentValue interface{} = arguments
	prefix := "fc_"
	switch item.Type {
	case "custom_tool_call":
		prefix, argumentValue = "ctc_", gjson.Get(arguments, "input").String()
	case "tool_search_call":
		prefix, argumentValue = "tsc_", gjson.Parse(arguments).Value()
	}
	return prefix + callID, item.Type, item.Name, item.Namespace, item.Execution, argumentValue
}

func buildChatToolCallOutputItem(callID string, name string, arguments string, toolContext map[string]customToolSpec) map[string]interface{} {
	itemID, itemType, itemName, namespace, execution, argumentValue := classifyChatToolCall(name, callID, arguments, toolContext)
	return chatToolOutputItem(itemID, itemType, itemName, namespace, execution, argumentValue, callID, "completed")
}

func chatToolOutputItem(itemID, itemType, itemName, namespace, execution string, argumentValue any, callID, status string) map[string]any {
	item := map[string]any{
		"id":      itemID,
		"type":    itemType,
		"status":  status,
		"call_id": callID,
	}

	switch itemType {
	case "custom_tool_call":
		item["name"] = itemName
		item["input"] = argumentValue
	case "tool_search_call":
		item["execution"] = execution
		item["arguments"] = argumentValue
	default:
		item["name"] = itemName
		item["arguments"] = argumentValue
		if namespace != "" {
			item["namespace"] = namespace
		}
	}

	return item
}

// ConvertOpenAIChatToResponsesNonStream 将 OpenAI Chat Completions 响应转换为 Responses 格式（非流式）
func ConvertOpenAIChatToResponsesNonStream(_ context.Context, _ string, originalRequestRawJSON, _, rawJSON []byte, _ *any, toolContexts ...*ResponseToolContext) (string, error) {
	if err := contract.ValidateResponse("openai", rawJSON); err != nil {
		return "", err
	}
	return convertOpenAIChatToResponsesNonStreamValidated(originalRequestRawJSON, rawJSON, toolContexts...)
}

func convertOpenAIChatToResponsesNonStreamValidated(originalRequestRawJSON, rawJSON []byte, toolContexts ...*ResponseToolContext) (string, error) {
	root := gjson.ParseBytes(rawJSON)
	toolContext := responseTools(originalRequestRawJSON, toolContexts...)

	responseID := root.Get("id").String()
	if responseID == "" {
		responseID = fmt.Sprintf("resp_%d", time.Now().UnixNano())
	}
	createdAt := root.Get("created").Int()
	if createdAt == 0 {
		createdAt = time.Now().Unix()
	}

	resp := map[string]any{
		"id": responseID, "object": "response", "created_at": createdAt, "status": "completed",
		"background": false, "error": nil, "incomplete_details": nil,
	}
	echoResponsesRequest(resp, originalRequestRawJSON, true)

	var outputs []interface{}
	var textBuf strings.Builder
	var reasoningBuf strings.Builder

	for _, choice := range root.Get("choices").Array() {
		message := choice.Get("message")
		if !message.Exists() {
			continue
		}

		// 处理 reasoning_content
		if reasoning := message.Get("reasoning_content"); reasoning.Exists() && reasoning.String() != "" {
			reasoningBuf.WriteString(reasoning.String())
		}

		// 处理 content
		if content := message.Get("content"); content.Exists() && content.String() != "" {
			textBuf.WriteString(content.String())
		}

		// 处理 tool_calls
		if toolCalls := message.Get("tool_calls"); toolCalls.Exists() && toolCalls.IsArray() {
			for _, tc := range toolCalls.Array() {
				callID := tc.Get("id").String()
				if callID == "" {
					callID = fmt.Sprintf("call_%d", len(outputs))
				}
				funcName := tc.Get("function.name").String()
				funcArgs := tc.Get("function.arguments").String()
				if _, err := restoreResponseToolItem(types.ResponsesItem{Type: "function_call", Name: funcName, CallID: callID, Arguments: funcArgs}, toolContext); err != nil {
					return "", fmt.Errorf("%w: %w", codec.ErrInvalidResponse, err)
				}
				outputs = append(outputs, buildChatToolCallOutputItem(callID, funcName, funcArgs, toolContext))
			}
		}
	}

	if result := arrangeResponsesOutputs(outputs, responseID, reasoningBuf.String(), textBuf.String()); len(result) > 0 {
		resp["output"] = result
	} else {
		resp["output"] = []any{}
	}

	var usage chatResponseUsage
	reasoningBytes := 0
	if rawUsage := root.Get("usage"); rawUsage.Exists() {
		usage.apply(rawUsage, true)
		reasoningBytes = reasoningBuf.Len()
	}
	resp["usage"] = usage.wire(reasoningBytes, true)
	encoded, err := codec.MarshalJSONNoEscape(resp)
	return string(encoded), err
}

// arrangeResponsesOutputs 按 reasoning → message → tool_calls 的顺序组装 output。
func arrangeResponsesOutputs(tools []any, responseID, reasoning, text string) []any {
	if reasoning == "" && text == "" {
		return tools
	}
	output := make([]any, 0, len(tools)+2)
	if reasoning != "" {
		output = append(output, responseReasoningItem(fmt.Sprintf("rs_%s_0", responseID), "completed", reasoning, "", true))
	}
	if text != "" {
		id := fmt.Sprintf("msg_%s_%d", responseID, len(output))
		output = append(output, responseTextItem(id, "completed", text, true))
	}
	return append(output, tools...)
}
