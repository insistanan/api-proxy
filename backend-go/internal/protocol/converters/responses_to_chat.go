package converters

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// ValidateResponsesToOpenAIChatRequest 对 raw JSON 快路径做协议兼容校验。
func ValidateResponsesToOpenAIChatRequest(inputRawJSON []byte) (validationErr error) {
	defer func() {
		if validationErr != nil && !types.IsUnsupportedProtocol(validationErr) {
			validationErr = &types.InvalidRequestError{Err: validationErr}
		}
	}()
	if !json.Valid(inputRawJSON) {
		return fmt.Errorf("Responses -> OpenAI Chat 请求不是合法 JSON")
	}
	root := gjson.ParseBytes(inputRawJSON)
	if !root.IsObject() {
		return fmt.Errorf("Responses -> OpenAI Chat 请求必须是对象")
	}

	if tools := root.Get("tools"); tools.Exists() {
		if err := validateResponsesToolsArray(tools, "Responses -> OpenAI Chat 的 tools"); err != nil {
			return err
		}
	}

	if toolChoice := root.Get("tool_choice"); toolChoice.Exists() {
		if _, err := chatToolChoice(toolChoice); err != nil {
			return err
		}
	}

	if reasoning := root.Get("reasoning"); reasoning.Exists() {
		if !reasoning.IsObject() {
			return fmt.Errorf("Responses -> OpenAI Chat 的 reasoning 必须是对象")
		}
		if effort := reasoning.Get("effort"); effort.Exists() {
			if _, err := NormalizeReasoningEffortForConstrainedUpstream(effort.String()); err != nil {
				return fmt.Errorf("OpenAI Chat %w", err)
			}
		}
	}

	if input := root.Get("input"); input.Exists() && input.IsArray() {
		var err error
		input.ForEach(func(key, item gjson.Result) bool {
			itemType := item.Get("type").String()
			switch itemType {
			case "function_call", "custom_tool_call", "tool_search_call":
				if item.Get("call_id").String() == "" {
					err = fmt.Errorf("OpenAI Chat input 第 %d 项 %s 缺少 call_id", key.Int(), itemType)
					return false
				}
				if itemType != "tool_search_call" && item.Get("name").String() == "" {
					err = fmt.Errorf("OpenAI Chat input 第 %d 项 %s 缺少 name", key.Int(), itemType)
					return false
				}
				if itemType != "custom_tool_call" {
					if args := item.Get("arguments"); args.Exists() {
						if err = validateResponsesCallArguments(args, key.Int(), itemType); err != nil {
							return false
						}
					}
				}
			case "function_call_output", "custom_tool_call_output":
				if content := responsesToolOutputContent(item); content.IsArray() {
					if _, hasImage := responsesToolOutputBlocks(content.Value()); hasImage {
						if _, _, err = SplitToolResultForChat(item.Get("call_id").String(), content.Value(), false); err != nil {
							return false
						}
					}
				}
			case "additional_tools", "tool_search_output":
				if tools := item.Get("tools"); tools.Exists() {
					if err = validateResponsesToolsArray(tools, fmt.Sprintf("OpenAI Chat input 第 %d 项 %s.tools", key.Int(), itemType)); err != nil {
						return false
					}
				}
			}
			return true
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func validateResponsesToolsArray(tools gjson.Result, label string) error {
	if !tools.IsArray() {
		return fmt.Errorf("%s 必须是数组", label)
	}

	var err error
	tools.ForEach(func(key, tool gjson.Result) bool {
		if !tool.IsObject() {
			err = fmt.Errorf("%s 第 %d 项必须是对象", label, key.Int())
			return false
		}
		if toolType := tool.Get("type"); toolType.Exists() && toolType.Type != gjson.String {
			err = fmt.Errorf("%s 第 %d 项 type 必须是字符串", label, key.Int())
			return false
		}
		toolType := tool.Get("type").String()
		if toolType != "" && toolType != "function" && toolType != "custom" && toolType != "namespace" && toolType != "tool_search" && toolType != "web_search" && toolType != "web_search_preview" {
			err = &types.UnsupportedProtocolError{Err: fmt.Errorf("OpenAI Chat 不支持第 %d 个 Responses tool type %q", key.Int(), toolType)}
			return false
		}
		if toolType == "web_search" || toolType == "web_search_preview" {
			err = &types.UnsupportedProtocolError{Err: fmt.Errorf("OpenAI Chat 转换不支持 Responses 内置 web_search 的服务器执行与回程，请使用原生 Responses 渠道")}
			return false
		}
		if toolType == "tool_search" {
			return true
		}
		if toolType == "namespace" {
			if name := tool.Get("name"); name.Type != gjson.String || name.String() == "" {
				err = fmt.Errorf("%s 第 %d 项缺少 name", label, key.Int())
				return false
			}
			if nested := tool.Get("tools"); nested.Exists() {
				err = validateResponsesToolsArray(nested, fmt.Sprintf("%s 第 %d 项 namespace.tools", label, key.Int()))
				if err != nil {
					return false
				}
			}
			return true
		}
		for _, field := range []string{"name", "function.name"} {
			if name := tool.Get(field); name.Exists() && name.Type != gjson.String {
				err = fmt.Errorf("%s 第 %d 项 %s 必须是字符串", label, key.Int(), field)
				return false
			}
		}
		name := tool.Get("name").String()
		if nested := tool.Get("function.name"); nested.Exists() && nested.String() != "" {
			name = nested.String()
		}
		if name == "" {
			err = fmt.Errorf("%s 第 %d 项缺少 function.name", label, key.Int())
			return false
		}
		return true
	})
	return err
}

func validateResponsesCallArguments(args gjson.Result, index int64, itemType string) error {
	switch args.Type {
	case gjson.String:
		if !json.Valid([]byte(args.String())) {
			return fmt.Errorf("OpenAI Chat input 第 %d 项 %s arguments 不是合法 JSON", index, itemType)
		}
	case gjson.JSON:
		if !json.Valid([]byte(args.Raw)) {
			return fmt.Errorf("OpenAI Chat input 第 %d 项 %s arguments 不是合法 JSON", index, itemType)
		}
	default:
		raw := strings.TrimSpace(args.Raw)
		if raw != "" && !json.Valid([]byte(raw)) {
			return fmt.Errorf("OpenAI Chat input 第 %d 项 %s arguments 不是合法 JSON", index, itemType)
		}
	}
	return nil
}

func buildResponsesChatRequest(model string, root gjson.Result, stream bool) (map[string]any, error) {
	messages := make([]map[string]any, 0)
	if instructions := root.Get("instructions").String(); instructions != "" {
		messages = append(messages, chatMessage("system", instructions))
	}
	input := root.Get("input")
	switch {
	case input.IsArray():
		var err error
		messages, err = appendResponsesChatMessages(messages, input)
		if err != nil {
			return nil, err
		}
	case input.Type == gjson.String:
		messages = append(messages, chatMessage("user", input.String()))
	}
	out := map[string]any{"model": model, "messages": messages, "stream": stream}
	if stream {
		out["stream_options"] = map[string]bool{"include_usage": true}
	}
	for _, key := range []string{"prompt_cache_key", "prompt_cache_retention"} {
		if value := root.Get(key); value.Exists() {
			out[key] = value.Value()
		}
	}
	budget := root.Get("max_output_tokens")
	if !budget.Exists() {
		budget = root.Get("max_tokens")
	}
	if budget.Exists() {
		out[ChatOutputTokenLimitField(model)] = budget.Int()
	}
	for _, key := range []string{"temperature", "top_p", "frequency_penalty", "presence_penalty"} {
		if value := root.Get(key); value.Exists() && (key == "temperature" || key == "top_p" || value.Float() != 0) {
			out[key] = value.Float()
		}
	}
	stop := root.Get("stop")
	if stop.Type == gjson.String && stop.String() != "" {
		out["stop"] = []string{stop.String()}
	} else if values := stop.Array(); stop.IsArray() && len(values) > 0 {
		stops := make([]string, 0, len(values))
		for _, value := range values {
			stops = append(stops, value.String())
		}
		out["stop"] = stops
	}
	if user := root.Get("user"); user.Exists() {
		out["user"] = user.String()
	}
	if raw := root.Get("reasoning.effort"); raw.Exists() {
		effort, err := NormalizeReasoningEffortForConstrainedUpstream(raw.String())
		if err != nil {
			return nil, err
		}
		// Chat 用省略字段表示自动。
		if effort != "" && effort != "auto" {
			out["reasoning_effort"] = effort
		}
	}

	definitions, err := collectResponsesToolDefinitions(root.Get("tools").Value(), input.Value())
	if err != nil {
		return nil, fmt.Errorf("构建 OpenAI Chat tools 失败: %w", err)
	}
	tools, err := mapResponsesTools(definitions, "OpenAI Chat", openAIChatTool)
	if err != nil {
		return nil, fmt.Errorf("转换 OpenAI Chat tools 失败: %w", err)
	}
	if len(tools) == 0 {
		return out, nil
	}
	out["tools"] = tools
	if parallel := root.Get("parallel_tool_calls"); parallel.Exists() {
		out["parallel_tool_calls"] = parallel.Bool()
	}
	if raw := root.Get("tool_choice"); raw.Exists() {
		choice, err := chatToolChoice(raw)
		if err != nil {
			return nil, err
		}
		out["tool_choice"] = choice
	}
	return out, nil
}

func chatToolChoice(choice gjson.Result) (any, error) {
	if choice.Type == gjson.String {
		switch value := choice.String(); value {
		case "auto", "none", "required":
			return value, nil
		default:
			return nil, fmt.Errorf("OpenAI Chat 不支持 tool_choice=%q", value)
		}
	}
	if !choice.IsObject() {
		return nil, fmt.Errorf("Responses -> OpenAI Chat 的 tool_choice 必须是字符串或对象")
	}
	typ := choice.Get("type")
	if typ.Exists() && typ.Type != gjson.String {
		return nil, fmt.Errorf("OpenAI Chat tool_choice.type 必须是字符串")
	}
	switch typ.String() {
	case "tool_search":
		return openAIChatTool(map[string]any{"name": openAIChatToolSearchName}), nil
	case "web_search", "web_search_preview":
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("OpenAI Chat 转换不支持 Responses 内置 web_search tool_choice，请使用原生 Responses 渠道")}
	case "", "function", "custom":
	default:
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("OpenAI Chat 不支持 tool_choice.type=%q", typ.String())}
	}
	name := ""
	for _, field := range []string{"name", "function.name"} {
		if value := choice.Get(field); value.Exists() {
			if value.Type != gjson.String {
				return nil, fmt.Errorf("OpenAI Chat tool_choice.%s 必须是字符串", field)
			}
			if value.String() != "" {
				name = value.String()
			}
		}
	}
	if name == "" {
		return nil, fmt.Errorf("OpenAI Chat tool_choice 对象缺少 function.name 或 name")
	}
	if namespace := choice.Get("namespace").String(); strings.TrimSpace(namespace) != "" {
		name = flattenNamespaceToolName(namespace, name)
	}
	return openAIChatTool(map[string]any{"name": name}), nil
}

// 原始 reasoning_text 关联到同一 assistant 回合，摘要不能替代原文。
func appendResponsesChatMessages(messages []map[string]any, input gjson.Result) ([]map[string]any, error) {
	var assistant map[string]interface{}
	var pendingReasoning strings.Builder
	var pendingToolCalls []types.OpenAIToolCall
	flushAssistant := func() {
		if assistant == nil && pendingReasoning.Len() == 0 && len(pendingToolCalls) == 0 {
			return
		}
		if assistant == nil {
			assistant = map[string]interface{}{"role": "assistant", "content": nil}
		}
		if pendingReasoning.Len() > 0 {
			assistant["reasoning_content"] = pendingReasoning.String()
		}
		if len(pendingToolCalls) > 0 {
			assistant["tool_calls"] = pendingToolCalls
		}
		messages = append(messages, assistant)
		assistant = nil
		pendingReasoning.Reset()
		pendingToolCalls = nil
	}

	// Chat 要求同一批 tool 消息连续，图片 user 消息要等这一批结束后再写。
	var toolImages []map[string]interface{}
	flushToolImages := func() {
		if len(toolImages) > 0 {
			messages = append(messages, chatMessage("user", toolImages))
			toolImages = nil
		}
	}

	for _, item := range input.Array() {
		itemType := item.Get("type").String()
		if itemType == "additional_tools" {
			// 声明不打断 assistant/tool 批次，实际工具由独立的 tools 收集器处理。
			continue
		}
		if itemType != "function_call_output" && itemType != "custom_tool_call_output" && itemType != "tool_search_output" {
			flushToolImages()
		}

		// 如果没有 type 但有 role，则视为 message
		if itemType == "" && item.Get("role").String() != "" {
			itemType = "message"
		}

		switch itemType {
		case "message", "text":
			if normalizeResponsesMessageRole(item.Get("role").String()) == "assistant" {
				if assistant != nil {
					flushAssistant()
				}
				assistant = convertMessageItem(item)
			} else {
				flushAssistant()
				messages = append(messages, convertMessageItem(item))
			}

		case "function_call", "custom_tool_call", "tool_search_call":
			pendingToolCalls = append(pendingToolCalls, convertFunctionCallItem(item))

		case "function_call_output", "custom_tool_call_output", "tool_search_output":
			flushAssistant()
			message, images, err := convertFunctionCallOutputItem(item)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message)
			toolImages = append(toolImages, images...)
		case "reasoning":
			if assistant != nil || len(pendingToolCalls) > 0 {
				flushAssistant()
			}
			pendingReasoning.WriteString(extractOriginalResponsesReasoning(item))
		default:
			flushAssistant()
		}

	}

	flushAssistant()
	flushToolImages()
	return messages, nil
}

func extractOriginalResponsesReasoning(item gjson.Result) string {
	var original strings.Builder
	item.Get("content").ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").String() == "reasoning_text" {
			original.WriteString(part.Get("text").String())
		}
		return true
	})
	return original.String()
}

func chatMessage(role string, content any) map[string]any {
	return map[string]any{"role": role, "content": content}
}

func convertMessageItem(item gjson.Result) map[string]any {
	content := item.Get("content")
	var value any = ""
	if content.Type == gjson.String {
		value = content.String()
	} else if content.IsArray() {
		if blocks := convertResponsesContentArrayToOpenAIContent(content); blocks != nil {
			value = blocks
		}
	}
	return chatMessage(normalizeResponsesMessageRole(item.Get("role").String()), value)
}

func convertResponsesContentArrayToOpenAIContent(content gjson.Result) interface{} {
	var blocks []map[string]interface{}
	var texts []string

	content.ForEach(func(_, contentItem gjson.Result) bool {
		var block map[string]interface{}
		if err := json.Unmarshal([]byte(contentItem.Raw), &block); err != nil {
			return true
		}
		if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
			if blocks != nil {
				blocks = append(blocks, map[string]interface{}{"type": "text", "text": text})
			} else {
				texts = append(texts, text)
			}
			return true
		}
		if imageBlock, ok := visionmedia.ToOpenAIImageContentBlock(block); ok {
			if blocks == nil {
				blocks = make([]map[string]interface{}, 0, len(texts)+1)
				for _, text := range texts {
					blocks = append(blocks, map[string]interface{}{"type": "text", "text": text})
				}
			}
			blocks = append(blocks, imageBlock)
		}
		return true
	})

	if blocks != nil {
		return blocks
	}
	if len(texts) == 0 {
		return nil
	}
	return strings.Join(texts, "")
}

func convertFunctionCallItem(item gjson.Result) types.OpenAIToolCall {
	name := item.Get("name").String()
	arguments := stringifyResponsesArguments(item.Get("arguments"))
	switch item.Get("type").String() {
	case "tool_search_call":
		name = openAIChatToolSearchName
	case "function_call":
		if namespace := item.Get("namespace").String(); strings.TrimSpace(namespace) != "" {
			name = flattenNamespaceToolName(namespace, name)
		}
	case "custom_tool_call":
		arguments = string(codec.MustMarshal(map[string]string{"input": item.Get("input").String()}))
	}
	if strings.TrimSpace(name) == "" {
		name = ""
	}
	return types.OpenAIToolCall{
		ID: item.Get("call_id").String(), Type: "function",
		Function: types.OpenAIToolCallFunction{Name: name, Arguments: arguments},
	}
}

func stringifyResponsesArguments(arguments gjson.Result) string {
	value := arguments.Raw
	if arguments.Type == gjson.String {
		value = arguments.String()
	}
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return "{}"
}

// Chat 的 tool 消息只能放文本；图片留给整批 tool 消息之后的 user 消息。
func convertFunctionCallOutputItem(item gjson.Result) (map[string]any, []map[string]any, error) {
	callID := item.Get("call_id").String()
	text := stringifyResponsesToolOutputResult(item)
	var images []map[string]any
	if content := responsesToolOutputContent(item); content.IsArray() {
		if value := content.Value(); responsesToolOutputHasImage(value) {
			var err error
			text, images, err = SplitToolResultForChat(callID, value, false)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	message := chatMessage("tool", text)
	message["tool_call_id"] = callID
	return message, images, nil
}

func responsesToolOutputHasImage(content any) bool {
	_, hasImage := responsesToolOutputBlocks(content)
	return hasImage
}

func responsesToolOutputContent(item gjson.Result) gjson.Result {
	if output := item.Get("output"); output.Exists() {
		return output
	}
	return item.Get("content")
}

func stringifyResponsesToolOutputResult(item gjson.Result) string {
	if output := item.Get("output"); output.Exists() {
		if output.Type == gjson.String {
			return output.String()
		}
		if strings.TrimSpace(output.Raw) != "" {
			return output.Raw
		}
	}
	if content := item.Get("content"); content.Exists() {
		if content.Type == gjson.String {
			return content.String()
		}
		if strings.TrimSpace(content.Raw) != "" {
			return content.Raw
		}
	}
	if tools := item.Get("tools"); tools.Exists() && strings.TrimSpace(tools.Raw) != "" {
		return tools.Raw
	}
	return ""
}
