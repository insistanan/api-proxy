package providers

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// convertMessages 转换消息
func (p *GeminiProvider) convertMessages(claudeMessages []types.ClaudeMessage, snapshot GeminiShadowSnapshot) ([]map[string]interface{}, error) {
	messages := make([]map[string]interface{}, 0, len(claudeMessages))
	names := buildClaudeToolNameMap(claudeMessages)
	for _, message := range claudeMessages {
		// Gemini 的系统指令已写入 systemInstruction，不能再作为 user 重复发送。
		if message.Role == "system" {
			continue
		}
		converted, err := p.convertMessage(message, names)
		if err != nil {
			return nil, err
		}
		if converted == nil {
			continue
		}
		if message.Role == "assistant" {
			if err := restoreGeminiShadowMetadata(converted, message.Content, snapshot, p.stripThoughtSignature, p.injectDummyThoughtSignature); err != nil {
				return nil, fmt.Errorf("恢复 Gemini 影子元数据失败: %w", err)
			}
		}
		messages = append(messages, converted)
	}
	return messages, nil
}

func buildClaudeToolNameMap(messages []types.ClaudeMessage) map[string]string {
	toolNameByID := map[string]string{}
	for _, msg := range messages {
		if strings.ToLower(msg.Role) != "assistant" {
			continue
		}
		for _, block := range visionmedia.NormalizeContentBlocks(msg.Content) {
			blockType, _ := block["type"].(string)
			if blockType != "tool_use" {
				continue
			}
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			if id != "" && name != "" {
				toolNameByID[id] = name
			}
		}
	}
	return toolNameByID
}

func extractAssistantToolUseIDs(content interface{}) map[string]bool {
	ids := map[string]bool{}
	for _, block := range visionmedia.NormalizeContentBlocks(content) {
		if block["type"] == "tool_use" {
			if id, _ := block["id"].(string); id != "" {
				ids[id] = true
			}
		}
	}
	return ids
}

func geminiShadowReplayParts(content map[string]interface{}, stripThoughtSignature bool, injectDummyThoughtSignature bool) []interface{} {
	if len(content) == 0 {
		return nil
	}
	var parts []interface{}
	if rawParts, ok := content["parts"].([]interface{}); ok {
		parts = cloneInterface(rawParts).([]interface{})
	} else if rawArray, ok := content["parts"].([]map[string]interface{}); ok {
		parts = make([]interface{}, 0, len(rawArray))
		for _, part := range rawArray {
			parts = append(parts, cloneMapStringInterface(part))
		}
	} else {
		return nil
	}

	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]interface{})
		if !ok {
			continue
		}
		applyGeminiThoughtSignaturePolicy(part, stripThoughtSignature, injectDummyThoughtSignature)
		fc, ok := part["functionCall"].(map[string]interface{})
		if !ok {
			continue
		}
		id, _ := fc["id"].(string)
		if !shouldSendGeminiFunctionID(id) {
			delete(fc, "id")
		}
	}
	return parts
}

// convertMessage 转换单个消息
func (p *GeminiProvider) convertMessage(msg types.ClaudeMessage, toolNameByID map[string]string) (map[string]interface{}, error) {
	role := strings.ToLower(msg.Role)
	if role == "assistant" {
		role = "model"
	} else {
		role = "user"
	}

	parts := []interface{}{}

	// 处理字符串内容
	if str, ok := msg.Content.(string); ok {
		parts = append(parts, map[string]interface{}{
			"text": str,
		})
		return map[string]interface{}{
			"role":  role,
			"parts": parts,
		}, nil
	}

	contents := visionmedia.NormalizeContentBlocks(msg.Content)
	if len(contents) == 0 {
		return nil, nil
	}

	for _, content := range contents {
		contentType, _ := content["type"].(string)

		switch contentType {
		case "thinking":
			// Gemini contents 没有可透传的 Claude thinking 内容块。

		case "text":
			if text, ok := content["text"].(string); ok {
				parts = append(parts, map[string]interface{}{
					"text": text,
				})
			}

		case "image", "image_url", "input_image", "document":
			if part, ok := claudeBlockToGeminiInlineData(content); ok {
				parts = append(parts, part)
			}

		case "tool_use":
			id, _ := content["id"].(string)
			name, _ := content["name"].(string)
			input := content["input"]
			if input == nil {
				input = map[string]interface{}{}
			}
			if id != "" && name != "" {
				toolNameByID[id] = name
			}

			functionCall := map[string]interface{}{
				"name": name,
				"args": input,
			}
			if id != "" && shouldSendGeminiFunctionID(id) {
				functionCall["id"] = id
			}
			part := map[string]interface{}{"functionCall": functionCall}
			applyGeminiThoughtSignaturePolicy(part, p.stripThoughtSignature, p.injectDummyThoughtSignature)

			parts = append(parts, part)

		case "tool_result":
			toolUseID, _ := content["tool_use_id"].(string)
			name := toolNameByID[toolUseID]
			if name == "" {
				return nil, fmt.Errorf("Claude -> Gemini 无法解析 tool_result 对应的 functionResponse.name: tool_use_id=%q", toolUseID)
			}

			response, media := geminiFunctionResponse(content)
			functionResponse := map[string]interface{}{
				"name":     name,
				"response": response,
			}
			if len(media) > 0 {
				functionResponse["parts"] = media
			}
			if toolUseID != "" && shouldSendGeminiFunctionID(toolUseID) {
				functionResponse["id"] = toolUseID
			}

			parts = append(parts, map[string]interface{}{"functionResponse": functionResponse})
		}
	}

	if len(parts) == 0 {
		return nil, nil
	}

	return map[string]interface{}{
		"role":  role,
		"parts": parts,
	}, nil
}

// geminiFunctionResponse 构造 functionResponse.response；is_error 以 error 标记保留失败语义。
// 结果中的图片放入 functionResponse.parts（Gemini 3 起的多模态工具结果），response 只保留文本。
func geminiFunctionResponse(block map[string]interface{}) (map[string]interface{}, []map[string]interface{}) {
	content := block["content"]
	var media []map[string]interface{}
	var texts []string
	for _, item := range visionmedia.NormalizeContentBlocks(content) {
		switch item["type"] {
		case "image", "input_image", "image_url":
			if part, ok := claudeBlockToGeminiInlineData(item); ok {
				media = append(media, part)
			}
		default:
			if text, ok := visionmedia.ExtractTextFromBlock(item); ok {
				texts = append(texts, text)
			}
		}
	}
	if content == nil {
		content = ""
	}
	if len(texts) > 0 || len(media) > 0 {
		content = strings.Join(texts, "\n")
	}
	response := map[string]interface{}{"content": content}
	if isError, _ := block["is_error"].(bool); isError {
		response["error"] = true
	}
	return response, media
}

func shouldSendGeminiFunctionID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if strings.HasPrefix(id, geminiSynthesizedIDPrefix) || strings.HasPrefix(id, "toolu_") {
		return false
	}
	return true
}

func synthesizeGeminiToolCallID() string {
	return fmt.Sprintf("%s%s", geminiSynthesizedIDPrefix, uuid.NewString())
}

// geminiFunctionCallKey 只用于同一条流内的去重。Gemini 原生流通常只发送一次
// 完整 functionCall，但兼容网关可能在后续 chunk 重复发送相同对象；没有稳定 id
// 时用名称和参数的规范表示识别它。不同参数仍视为不同调用，避免吞掉真实调用。

func rectifyGeminiFunctionCallIDs(parts []interface{}) {
	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]interface{})
		if !ok {
			continue
		}
		fc, ok := part["functionCall"].(map[string]interface{})
		if !ok {
			continue
		}
		id, _ := fc["id"].(string)
		if strings.TrimSpace(id) == "" {
			fc["id"] = synthesizeGeminiToolCallID()
		}
	}
}

func visibleGeminiShadowParts(parts []interface{}) []interface{} {
	out := make([]interface{}, 0, len(parts))
	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]interface{})
		if !ok {
			continue
		}
		if isGeminiThoughtPart(part) {
			continue
		}
		out = append(out, cloneMapStringInterface(part))
	}
	return out
}

func isGeminiThoughtPart(part map[string]interface{}) bool {
	if thought, ok := part["thought"].(bool); ok {
		return thought
	}
	if thought, ok := part["thought"].(string); ok {
		return thought != "" && thought != "false"
	}
	return false
}

func buildGeminiShadowTurnFromParts(parts []interface{}) GeminiShadowTurn {
	visibleParts := visibleGeminiShadowParts(parts)
	return GeminiShadowTurn{
		AssistantContent: map[string]interface{}{"parts": visibleParts},
		ToolCalls:        extractGeminiShadowToolCalls(visibleParts),
	}
}

func geminiShadowTurnHasParts(turn GeminiShadowTurn) bool {
	parts, ok := turn.AssistantContent["parts"].([]interface{})
	return ok && len(parts) > 0
}

func extractGeminiShadowToolCalls(parts []interface{}) []GeminiShadowToolCall {
	toolCalls := make([]GeminiShadowToolCall, 0)
	for _, rawPart := range parts {
		part, ok := rawPart.(map[string]interface{})
		if !ok {
			continue
		}
		if isGeminiThoughtPart(part) {
			continue
		}
		fc, ok := part["functionCall"].(map[string]interface{})
		if !ok {
			continue
		}
		id, _ := fc["id"].(string)
		if id == "" {
			id = synthesizeGeminiToolCallID()
			fc["id"] = id
		}
		name, _ := fc["name"].(string)
		toolCalls = append(toolCalls, GeminiShadowToolCall{
			ID:               id,
			Name:             name,
			Args:             fc["args"],
			ThoughtSignature: extractGeminiThoughtSignature(part),
		})
	}
	return toolCalls
}

func extractGeminiThoughtSignature(part map[string]interface{}) string {
	for _, key := range []string{"thoughtSignature", "thought_signature"} {
		if sig, _ := part[key].(string); sig != "" {
			return sig
		}
	}
	if fc, ok := part["functionCall"].(map[string]interface{}); ok {
		for _, key := range []string{"thoughtSignature", "thought_signature"} {
			if sig, _ := fc[key].(string); sig != "" {
				return sig
			}
		}
	}
	return ""
}

func applyGeminiThoughtSignaturePolicy(part map[string]interface{}, strip bool, injectDummy bool) {
	fc, _ := part["functionCall"].(map[string]interface{})
	if strip {
		delete(part, "thoughtSignature")
		delete(part, "thought_signature")
		delete(fc, "thoughtSignature")
		delete(fc, "thought_signature")
		return
	}
	if fc == nil {
		return
	}
	if _, exists := part["thoughtSignature"]; !exists {
		if sig, _ := fc["thoughtSignature"].(string); sig != "" {
			part["thoughtSignature"] = sig
		} else if sig, _ := fc["thought_signature"].(string); sig != "" {
			part["thoughtSignature"] = sig
		}
	}
	delete(fc, "thoughtSignature")
	delete(fc, "thought_signature")
	if !injectDummy {
		return
	}
	if extractGeminiThoughtSignature(part) != "" {
		return
	}
	part["thoughtSignature"] = types.DummyThoughtSignature
}

func claudeBlockToGeminiInlineData(block map[string]interface{}) (map[string]interface{}, bool) {
	part, ok := visionmedia.ToGeminiImagePart(block, false)
	if !ok {
		return nil, false
	}
	return map[string]interface{}{"inlineData": part.InlineData}, true
}
