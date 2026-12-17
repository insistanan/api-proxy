// 五协议内容安全片段提取，保留文本来源、工具身份和可改写路径。
package pipeline

import (
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

func extractMessagesSafetySegments(root map[string]interface{}) []SafetySegment {
	segments := make([]SafetySegment, 0, 8)
	appendRootTextSegments(&segments, "messages", safetySourceSystem, "system", root, "system")
	// 先扫描全部 assistant tool_use，建立 tool_use_id -> tool_name 映射，
	// 供后续 user tool_result 块按 tool_use_id 反查工具名。
	toolNameByID := make(map[string]string)
	messages, _ := root["messages"].([]interface{})
	for _, rawMessage := range messages {
		message, ok := rawMessage.(map[string]interface{})
		if !ok {
			continue
		}
		if strings.ToLower(codec.StringValue(message["role"])) != "assistant" {
			continue
		}
		blocks, _ := message["content"].([]interface{})
		for _, rawBlock := range blocks {
			block, ok := rawBlock.(map[string]interface{})
			if !ok || !equalString(block["type"], "tool_use") {
				continue
			}
			id := codec.StringValue(block["id"])
			name := codec.StringValue(block["name"])
			if id != "" && name != "" {
				toolNameByID[id] = name
			}
		}
	}
	for messageIndex, rawMessage := range messages {
		message, ok := rawMessage.(map[string]interface{})
		if !ok {
			continue
		}
		role := strings.ToLower(codec.StringValue(message["role"]))
		content, exists := message["content"]
		if !exists {
			continue
		}
		path := fmt.Sprintf("messages[%d].content", messageIndex)
		if role == "system" {
			appendKnownTextContent(&segments, "messages", safetySourceSystem, path, content, func(value string) {
				message["content"] = value
			})
			continue
		}
		if role == "assistant" {
			blocks, _ := content.([]interface{})
			for blockIndex, rawBlock := range blocks {
				block, ok := rawBlock.(map[string]interface{})
				if !ok || !equalString(block["type"], "tool_use") {
					continue
				}
				toolName := codec.StringValue(block["name"])
				if input, exists := block["input"]; exists {
					appendMutableJSONValue(&segments, "messages", safetySourceToolArgument,
						fmt.Sprintf("%s[%d].input", path, blockIndex), input, toolName, func(masked interface{}) { block["input"] = masked })
				}
			}
			appendKnownTextContent(&segments, "messages", safetySourceAssistant, path, content, func(value string) {
				message["content"] = value
			})
			continue
		}
		if role != "user" {
			continue
		}
		if text, ok := content.(string); ok {
			appendMapStringSegment(&segments, "messages", safetySourceUser, path, message, "content", text)
			continue
		}
		blocks, _ := content.([]interface{})
		for blockIndex, rawBlock := range blocks {
			block, ok := rawBlock.(map[string]interface{})
			if !ok {
				continue
			}
			blockPath := fmt.Sprintf("%s[%d]", path, blockIndex)
			switch codec.StringValue(block["type"]) {
			case "tool_result":
				toolName := toolNameByID[codec.StringValue(block["tool_use_id"])]
				if value, exists := block["content"]; exists {
					appendMutableJSONValue(&segments, "messages", safetySourceToolResult, blockPath+".content", value, toolName, func(masked interface{}) { block["content"] = masked })
				}
			case "", "text", "input_text":
				appendMapTextField(&segments, "messages", safetySourceUser, blockPath, block)
			}
		}
	}
	return segments
}

func extractChatSafetySegments(root map[string]interface{}) []SafetySegment {
	segments := make([]SafetySegment, 0, 8)
	messages, _ := root["messages"].([]interface{})
	toolNameByID := make(map[string]string)
	for _, rawMessage := range messages {
		message, _ := rawMessage.(map[string]interface{})
		if !equalString(message["role"], "assistant") {
			continue
		}
		calls, _ := message["tool_calls"].([]interface{})
		for _, rawCall := range calls {
			call, _ := rawCall.(map[string]interface{})
			function, _ := call["function"].(map[string]interface{})
			if id := codec.StringValue(call["id"]); id != "" {
				toolNameByID[id] = codec.StringValue(function["name"])
			}
		}
	}
	for messageIndex, rawMessage := range messages {
		message, ok := rawMessage.(map[string]interface{})
		if !ok {
			continue
		}
		role := strings.ToLower(codec.StringValue(message["role"]))
		source := ""
		switch role {
		case "user":
			source = safetySourceUser
		case "system", "developer":
			source = safetySourceSystem
		case "tool", "function":
			source = safetySourceToolResult
		case "assistant":
			appendChatMessageToolArguments(&segments, "messages", messageIndex, message)
			for _, key := range []string{"reasoning_content", "reasoning"} {
				if text, ok := message[key].(string); ok {
					appendMapStringSegment(&segments, "chat", safetySourceAssistant, fmt.Sprintf("messages[%d].%s", messageIndex, key), message, key, text)
				}
			}
			source = safetySourceAssistant
		default:
			continue
		}
		content, exists := message["content"]
		if !exists {
			continue
		}
		path := fmt.Sprintf("messages[%d].content", messageIndex)
		if source == safetySourceToolResult {
			toolName := codec.StringValue(message["name"])
			if toolName == "" {
				toolName = toolNameByID[codec.StringValue(message["tool_call_id"])]
			}
			appendMutableJSONValue(&segments, "chat", source, path, content, toolName, func(masked interface{}) { message["content"] = masked })
			continue
		}
		appendKnownTextContent(&segments, "chat", source, path, content, func(value string) {
			message["content"] = value
		})
	}
	return segments
}

func extractResponsesSafetySegments(root map[string]interface{}) ([]SafetySegment, error) {
	segments := make([]SafetySegment, 0, 8)
	appendRootTextSegments(&segments, "responses", safetySourceSystem, "instructions", root, "instructions")
	input, exists := root["input"]
	if !exists {
		return segments, nil
	}
	if text, ok := input.(string); ok {
		appendMapStringSegment(&segments, "responses", safetySourceUser, "input", root, "input", text)
		return segments, nil
	}
	items, ok := input.([]interface{})
	if !ok {
		return nil, fmt.Errorf("内容安全无法检查 Responses input：必须为文本或条目数组")
	}
	// 先扫描工具调用条目，建立
	// call_id -> tool_name 映射，供后续 output 项按 call_id 反查工具名。
	toolNameByCallID := make(map[string]string)
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]interface{})
		if !ok {
			continue
		}
		itemType := strings.ToLower(codec.StringValue(item["type"]))
		if !strings.HasSuffix(itemType, "_call") {
			continue
		}
		callID := codec.StringValue(item["call_id"])
		toolName := codec.StringValue(item["name"])
		if toolName == "" {
			toolName = strings.TrimSuffix(itemType, "_call")
		}
		if callID != "" && toolName != "" {
			toolNameByCallID[callID] = toolName
		}
	}
	for itemIndex, rawItem := range items {
		item, ok := rawItem.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("内容安全无法检查 Responses input[%d]：条目必须为对象", itemIndex)
		}
		itemType := strings.ToLower(codec.StringValue(item["type"]))
		path := fmt.Sprintf("input[%d]", itemIndex)
		switch itemType {
		case "additional_tools":
			appendToolDefinitionSegments(&segments, "responses", path+".tools", item["tools"])
			continue
		case "function_call_output", "custom_tool_call_output", "tool_search_output", "local_shell_call_output", "shell_call_output", "apply_patch_call_output", "mcp_call_output", "computer_call_output", "code_interpreter_call_output":
			toolName := toolNameByCallID[codec.StringValue(item["call_id"])]
			if toolName == "" {
				toolName = strings.TrimSuffix(strings.TrimSuffix(itemType, "_output"), "_call")
			}
			if output, exists := item["output"]; exists {
				appendMutableJSONValue(&segments, "responses", safetySourceToolResult, path+".output", output, toolName, func(masked interface{}) { item["output"] = masked })
			}
			continue
		case "function_call", "custom_tool_call", "tool_search_call", "local_shell_call", "shell_call", "apply_patch_call", "mcp_call", "computer_call", "code_interpreter_call", "mcp_approval_request", "mcp_approval_response", "mcp_list_tools", "web_search_call", "file_search_call":
			toolName := codec.StringValue(item["name"])
			if toolName == "" {
				toolName = strings.TrimSuffix(itemType, "_call")
			}
			// 只扫描明确的业务字段，协议 ID、状态与签名保持不变。
			for _, field := range []string{"arguments", "input", "action", "commands", "operation", "code", "queries", "query", "output", "outputs", "results", "error", "tools", "reason"} {
				if value, exists := item[field]; exists {
					if field == "tools" {
						// MCP 返回的 schema 也受枚举/默认值不可改写约束。
						appendToolDefinitionSegments(&segments, "responses", path+".tools", value)
						continue
					}
					source := safetySourceToolArgument
					if field == "output" || field == "outputs" || field == "results" || field == "error" {
						source = safetySourceToolResult
					}
					appendMutableJSONValue(&segments, "responses", source, path+"."+field, value, toolName, func(masked interface{}) { item[field] = masked })
				}
			}
			continue
		case "input_file":
			appendResponsesFileSegments(&segments, path, item)
			continue
		case "item_reference", "input_image", "input_audio":
			// 引用与二进制媒体不含此管线支持的可读正文。
			continue
		case "compaction":
			start := len(segments)
			appendRootTextSegments(&segments, "responses", safetySourceAssistant, path+".content", item, "content")
			for i := start; i < len(segments); i++ {
				segments[i].Signed = true
			}
			continue
		case "input_text":
			appendMapTextField(&segments, "responses", safetySourceUser, path, item)
			continue
		case "output_text", "summary_text":
			appendMapTextField(&segments, "responses", safetySourceAssistant, path, item)
			continue
		case "reasoning":
			appendRootTextSegments(&segments, "responses", safetySourceAssistant, path+".summary", item, "summary")
			appendRootTextSegments(&segments, "responses", safetySourceAssistant, path+".content", item, "content")
			continue
		case "", "message":
			// 消息沿用角色分类；未知类型即使自带 role 也不能伪装为消息。
		default:
			return nil, fmt.Errorf("内容安全不支持 Responses 条目类型（%s），请使用已支持的条目", path)
		}
		role := strings.ToLower(codec.StringValue(item["role"]))
		source := ""
		switch role {
		case "user":
			source = safetySourceUser
		case "system", "developer":
			source = safetySourceSystem
		case "assistant":
			source = safetySourceAssistant
		default:
			return nil, fmt.Errorf("内容安全不支持 Responses 消息角色（%s）", path)
		}
		if content, exists := item["content"]; exists {
			appendKnownTextContent(&segments, "responses", source, path+".content", content, func(value string) {
				item["content"] = value
			})
		}
	}
	return segments, nil
}

func appendResponsesFileSegments(segments *[]SafetySegment, path string, item map[string]interface{}) {
	// file_data 是编码附件，不把 base64 当正文改写；可读名称/URL/文本仍需扫描。
	for _, field := range []string{"filename", "file_url", "text"} {
		if value, exists := item[field]; exists {
			appendMutableJSONValue(segments, "responses", safetySourceUser, path+"."+field, value, "", func(masked interface{}) { item[field] = masked })
		}
	}
}

func extractGeminiSafetySegments(root map[string]interface{}) []SafetySegment {
	segments := make([]SafetySegment, 0, 8)
	for _, field := range []string{"systemInstruction", "system_instruction"} {
		if instruction, ok := root[field].(map[string]interface{}); ok {
			appendGeminiTextParts(&segments, safetySourceSystem, field+".parts", instruction["parts"])
		}
	}
	contents, _ := root["contents"].([]interface{})
	for contentIndex, rawContent := range contents {
		content, ok := rawContent.(map[string]interface{})
		if !ok {
			continue
		}
		role := strings.ToLower(codec.StringValue(content["role"]))
		parts, _ := content["parts"].([]interface{})
		for partIndex, rawPart := range parts {
			part, ok := rawPart.(map[string]interface{})
			if !ok {
				continue
			}
			path := fmt.Sprintf("contents[%d].parts[%d]", contentIndex, partIndex)
			if functionResponse, exists := part["functionResponse"]; exists {
				toolName := ""
				if response, ok := functionResponse.(map[string]interface{}); ok {
					toolName = codec.StringValue(response["name"])
					if value, exists := response["response"]; exists {
						appendMutableJSONValue(&segments, "gemini", safetySourceToolResult, path+".functionResponse.response", value, toolName, func(masked interface{}) { response["response"] = masked })
					}
				}
				continue
			}
			if functionCall, exists := part["functionCall"]; exists {
				start := len(segments)
				toolName := ""
				if call, ok := functionCall.(map[string]interface{}); ok {
					toolName = codec.StringValue(call["name"])
					if args, exists := call["args"]; exists {
						appendMutableJSONValue(&segments, "gemini", safetySourceToolArgument, path+".functionCall.args", args, toolName, func(masked interface{}) { call["args"] = masked })
					}
				}
				markSignedSegments(segments[start:], part)
				continue
			}
			start := len(segments)
			if role == "" || role == "user" {
				appendMapTextField(&segments, "gemini", safetySourceUser, path, part)
			} else if role == "model" || role == "assistant" {
				appendMapTextField(&segments, "gemini", safetySourceAssistant, path, part)
			}
			markSignedSegments(segments[start:], part)
		}
	}
	return segments
}

func markSignedSegments(segments []SafetySegment, part map[string]interface{}) {
	if part["thoughtSignature"] == nil && part["thought_signature"] == nil {
		return
	}
	for i := range segments {
		segments[i].Signed = true
	}
}

// extractImagesSafetySegments 提取 Images API（/v1/images/generations|edits|variations）
// 请求体里的用户文本。Images 载荷只有 prompt 一个自由文本字段：model / n / size /
// quality / style / response_format 等都是枚举或数值，user 是终端用户标识而非正文，
// 因此这里不做投机式的字段清单扫描，只覆盖 prompt（含被拆成字符串数组的写法）。
//
// 注意本函数只覆盖 JSON 载荷；multipart/form-data 形态（/v1/images/edits 与
// variations 的常用写法）走请求前 Hook 的 multipart 分支，见 content_safety_multipart.go。
func extractImagesSafetySegments(root map[string]interface{}) []SafetySegment {
	segments := make([]SafetySegment, 0, 1)
	appendRootTextSegments(&segments, "images", safetySourceUser, "prompt", root, "prompt")
	return segments
}

func extractResponseToolArgumentSegments(apiType string, root map[string]interface{}) []SafetySegment {
	segments := make([]SafetySegment, 0, 4)
	switch strings.ToLower(apiType) {
	case "messages":
		blocks, _ := root["content"].([]interface{})
		for index, rawBlock := range blocks {
			block, ok := rawBlock.(map[string]interface{})
			if ok && equalString(block["type"], "tool_use") {
				appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("content[%d].input", index), block["input"], codec.StringValue(block["name"]))
			}
		}
	case "chat":
		choices, _ := root["choices"].([]interface{})
		for choiceIndex, rawChoice := range choices {
			choice, _ := rawChoice.(map[string]interface{})
			message, _ := choice["message"].(map[string]interface{})
			calls, _ := message["tool_calls"].([]interface{})
			for callIndex, rawCall := range calls {
				call, _ := rawCall.(map[string]interface{})
				function, _ := call["function"].(map[string]interface{})
				if arguments, exists := function["arguments"]; exists {
					appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("choices[%d].message.tool_calls[%d].function.arguments", choiceIndex, callIndex), arguments, codec.StringValue(function["name"]))
				}
			}
			if functionCall, ok := message["function_call"].(map[string]interface{}); ok {
				if arguments, exists := functionCall["arguments"]; exists {
					appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("choices[%d].message.function_call.arguments", choiceIndex), arguments, codec.StringValue(functionCall["name"]))
				}
			}
		}
	case "responses":
		outputs, _ := root["output"].([]interface{})
		for index, rawOutput := range outputs {
			output, ok := rawOutput.(map[string]interface{})
			if !ok {
				continue
			}
			switch strings.ToLower(codec.StringValue(output["type"])) {
			case "function_call", "custom_tool_call", "tool_search_call":
				if arguments, exists := output["arguments"]; exists {
					appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("output[%d].arguments", index), arguments, codec.StringValue(output["name"]))
				}
				if input, exists := output["input"]; exists {
					appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("output[%d].input", index), input, codec.StringValue(output["name"]))
				}
			}
		}
	case "gemini":
		candidates, _ := root["candidates"].([]interface{})
		for candidateIndex, rawCandidate := range candidates {
			candidate, _ := rawCandidate.(map[string]interface{})
			content, _ := candidate["content"].(map[string]interface{})
			parts, _ := content["parts"].([]interface{})
			for partIndex, rawPart := range parts {
				part, _ := rawPart.(map[string]interface{})
				if call, ok := part["functionCall"].(map[string]interface{}); ok {
					appendImmutableJSONSegmentWithTool(&segments, apiType, safetySourceToolArgument, fmt.Sprintf("candidates[%d].content.parts[%d].functionCall.args", candidateIndex, partIndex), call["args"], codec.StringValue(call["name"]))
				}
			}
		}
	}
	return segments
}
