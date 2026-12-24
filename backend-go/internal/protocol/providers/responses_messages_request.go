// Messages → Responses 请求转换：消息、工具与缓存参数。
package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

func claudeRequestToResponsesRequest(claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions, conversationID string, identity upstreamcontrol.Identity, chains ResponseChains) (*claudeResponsesRequest, error) {
	model := upstream.ResolveModel(claudeReq.Model)
	req := &claudeResponsesRequest{
		Model:  model,
		Input:  claudeMessagesToResponsesInput(claudeReq.Messages, upstream.IncludeHistoryThinking),
		Stream: claudeReq.Stream,
	}
	if systemText := extractSystemText(claudeReq.System); systemText != "" {
		req.Instructions = systemText
	}
	if claudeReq.MaxCompletionTokens > 0 {
		req.MaxOutputTokens = claudeReq.MaxCompletionTokens
	} else if claudeReq.MaxTokens > 0 {
		req.MaxOutputTokens = claudeReq.MaxTokens
	}
	if claudeReq.Temperature != nil {
		req.Temperature = claudeReq.Temperature
	}
	// top_p / stop_sequences 直传（cc-switch transform_responses.rs 同映射）。
	if claudeReq.TopP != nil {
		req.TopP = claudeReq.TopP
	}
	if len(claudeReq.StopSequences) > 0 {
		req.Stop = claudeReq.StopSequences
	}
	if len(claudeReq.Tools) > 0 {
		req.Tools = claudeToolsToResponsesTools(claudeReq.Tools)
	}
	if toolChoice := claudeToolChoiceToResponses(claudeReq.ToolChoice); toolChoice != nil {
		req.ToolChoice = toolChoice
	}
	// disable_parallel_tool_use → parallel_tool_calls=false。
	if claudeDisablesParallelTools(claudeReq.ToolChoice) {
		disabled := false
		req.ParallelToolCalls = &disabled
	}
	// output_config.format → text.format（JSON Schema 结构化输出）。
	if format, ok := claudeOutputFormatSchema(claudeReq.OutputConfig); ok {
		req.Text = map[string]interface{}{"format": format}
	}
	if reasoning, err := claudeReasoningToResponsesReasoning(claudeReq); err != nil {
		return nil, err
	} else if reasoning != nil {
		req.Reasoning = reasoning
	}
	// Claude metadata 仅用于代理内部识别会话。
	// 它在 Responses 中没有等价语义，且许多兼容网关会直接拒绝该字段，因此不向上游透传。
	// prompt_cache_key：默认发送以提升缓存亲和；渠道可 DisablePromptCacheKey 关闭。
	// retention 仅对官方 OpenAI 发送，避免第三方网关因未知字段拒请求。
	if !upstream.DisablePromptCacheKey {
		key, err := buildClaudeResponsesPromptCacheKey(claudeReq, upstream, model)
		if err != nil {
			return nil, err
		}
		req.PromptCacheKey = key
		if shouldSendOpenAIPromptCacheRetention(upstream) {
			req.PromptCacheRetention = "24h"
		}
	}

	// previous_response_id 链式上下文（可选）：仅发送“新增 messages 后缀”，减少重复传输。
	// 注意：官方仍对链上历史 input 计费；失败时由上层全量重试或清链。
	if upstream.EnablePreviousResponseID && conversationID != "" {
		if err := applyPreviousResponseIDChain(req, claudeReq, upstream, conversationID, model, identity, chains); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// shouldSendOpenAIPromptCacheRetention 仅官方 OpenAI 支持 prompt_cache_retention。
func shouldSendOpenAIPromptCacheRetention(upstream *conversion.ConversionOptions) bool {
	u, err := url.Parse(strings.TrimRight(upstream.GetEffectiveBaseURL(), "#"))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.openai.com" || strings.HasSuffix(host, ".api.openai.com")
}

func buildClaudeResponsesPromptCacheKey(claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions, model string) (string, error) {
	return buildClaudePromptCacheKey(claudeReq, upstream, model, "claude-messages-to-openai-responses-v2", "claude-resp-")
}

func buildClaudePromptCacheKey(claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions, model, protocol, prefix string) (string, error) {
	// 仅用稳定前缀字段做 cache key：system/tools/model/channel/baseURL。
	// system 文本与 tools schema 先做归一化，去掉 cache_control 等不影响语义的字段，避免 key 抖动。
	stableParts := map[string]interface{}{
		"protocol": protocol,
		"model":    model,
		"channel":  strings.TrimSpace(upstream.Name),
		"baseURL":  strings.TrimRight(upstream.GetEffectiveBaseURL(), "/#"),
		"system":   extractSystemText(claudeReq.System),
		"tools":    normalizeToolsForPromptCacheKey(claudeReq.Tools),
	}
	canonical, err := codec.CanonicalJSON(stableParts)
	if err != nil {
		return "", fmt.Errorf("生成 prompt_cache_key 失败: %w", err)
	}
	sum := sha256.Sum256([]byte(canonical))
	return prefix + hex.EncodeToString(sum[:])[:24], nil
}

// normalizeToolsForPromptCacheKey 生成用于 cache key 的稳定 tools 视图（忽略 cache_control 等）。
func normalizeToolsForPromptCacheKey(tools []types.ClaudeTool) []map[string]interface{} {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		out = append(out, map[string]interface{}{
			"name":        tool.Name,
			"description": tool.Description,
			"parameters":  tool.InputSchema,
		})
	}
	return out
}

func claudeMessagesToResponsesInput(messages []types.ClaudeMessage, includeHistoryThinking bool) []interface{} {
	items := make([]interface{}, 0, len(messages))
	for _, msg := range messages {
		switch msg.Role {
		case "system":
			items = append(items, responsesInputMessage("developer", []interface{}{
				map[string]interface{}{"type": "input_text", "text": extractSystemText(msg.Content)},
			}))
		case "assistant":
			items = append(items, claudeAssistantMessageToResponsesItems(msg, includeHistoryThinking)...)
		case "tool":
			items = append(items, claudeToolMessageToResponsesItems(msg)...)
		default:
			items = append(items, claudeUserMessageToResponsesItems(msg)...)
		}
	}
	return items
}

func responsesInputMessage(role string, content []interface{}) map[string]interface{} {
	return map[string]interface{}{
		"type":    "message",
		"role":    role,
		"content": content,
	}
}

func claudeUserMessageToResponsesItems(msg types.ClaudeMessage) []interface{} {
	blocks := visionmedia.NormalizeContentBlocks(msg.Content)
	if len(blocks) == 0 {
		if text, ok := msg.Content.(string); ok && text != "" {
			return []interface{}{responsesInputMessage("user", []interface{}{
				map[string]interface{}{"type": "input_text", "text": text},
			})}
		}
		return nil
	}

	var textBlocks []interface{}
	var items []interface{}
	for _, block := range blocks {
		blockType, _ := block["type"].(string)
		if blockType == "tool_result" {
			if len(textBlocks) > 0 {
				items = append(items, responsesInputMessage("user", textBlocks))
				textBlocks = nil
			}
			content := block["content"]
			items = append(items, claudeToolResultToResponsesItem(block, content))
			continue
		}
		if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
			textBlocks = append(textBlocks, map[string]interface{}{"type": "input_text", "text": text})
			continue
		}
		if imageBlock, ok := toResponsesImageContentBlock(block); ok {
			textBlocks = append(textBlocks, imageBlock)
		}
	}
	if len(textBlocks) > 0 {
		items = append(items, responsesInputMessage("user", textBlocks))
	}
	return items
}

func claudeAssistantMessageToResponsesItems(msg types.ClaudeMessage, includeHistoryThinking bool) []any {
	// 保留请求的原生字段集合（包括空 call_id/name），不依赖 ResponsesItem 的 omitempty。
	items := claudeAssistantItems(msg, includeHistoryThinking)
	wire := make([]any, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case "message":
			wire = append(wire, map[string]any{"type": item.Type, "role": item.Role, "content": item.Content})
		case "reasoning":
			wire = append(wire, map[string]any{"type": item.Type, "summary": item.Summary})
		case "function_call":
			wire = append(wire, map[string]any{"type": item.Type, "call_id": item.CallID, "name": item.Name, "arguments": item.Arguments})
		}
	}
	return wire
}

// 构建请求和匹配旧链使用相同的文本合并顺序，指纹忽略思考块。
func claudeAssistantItems(msg types.ClaudeMessage, includeHistoryThinking bool) []types.ResponsesItem {
	var textBlocks []any
	var items []types.ResponsesItem
	if text, ok := msg.Content.(string); ok && text != "" {
		textBlocks = append(textBlocks, map[string]any{"type": "output_text", "text": text})
	}
	for _, block := range visionmedia.NormalizeContentBlocks(msg.Content) {
		switch block["type"] {
		case "text":
			if text, _ := block["text"].(string); text != "" {
				textBlocks = append(textBlocks, map[string]any{"type": "output_text", "text": text})
			}
		case "thinking":
			if text, _ := block["thinking"].(string); includeHistoryThinking && text != "" {
				items = append(items, types.ResponsesItem{Type: "reasoning", Summary: []any{map[string]any{"type": "summary_text", "text": text}}})
			}
		case "tool_use":
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			args := string(codec.MustMarshal(block["input"]))
			if args == "" || args == "null" {
				args = "{}"
			}
			items = append(items, types.ResponsesItem{Type: "function_call", CallID: id, Name: name, Arguments: args})
		}
	}
	if len(textBlocks) > 0 {
		items = append([]types.ResponsesItem{{Type: "message", Role: "assistant", Content: textBlocks}}, items...)
	}
	return items
}

func claudeToolMessageToResponsesItems(msg types.ClaudeMessage) []interface{} {
	blocks := visionmedia.NormalizeContentBlocks(msg.Content)
	items := make([]interface{}, 0, len(blocks))
	for _, block := range blocks {
		if blockType, _ := block["type"].(string); blockType != "tool_result" {
			continue
		}
		content := block["content"]
		items = append(items, claudeToolResultToResponsesItem(block, content))
	}
	return items
}

func claudeToolsToResponsesTools(tools []types.ClaudeTool) []interface{} {
	out := make([]interface{}, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		out = append(out, map[string]interface{}{
			"type":        "function",
			"name":        tool.Name,
			"description": tool.Description,
			"parameters":  tool.InputSchema,
		})
	}
	return out
}

// claudeToolResultToResponsesItem 构造 function_call_output。
// is_error 编码为文本前缀；带图片时输出内容数组（Responses 原生支持多模态工具结果）。
func claudeToolResultToResponsesItem(block map[string]interface{}, content interface{}) map[string]interface{} {
	isError, _ := block["is_error"].(bool)
	item := map[string]interface{}{
		"type":    "function_call_output",
		"call_id": block["tool_use_id"],
	}
	images := toolResultResponsesImages(content)
	if len(images) == 0 {
		item["output"] = converters.EncodeToolResultText(content, isError)
		return item
	}
	outputs := make([]interface{}, 0, len(images)+1)
	outputs = append(outputs, map[string]interface{}{
		"type": "input_text", "text": converters.EncodeToolResultText(content, isError),
	})
	for _, image := range images {
		outputs = append(outputs, image)
	}
	item["output"] = outputs
	return item
}

func toolResultResponsesImages(content interface{}) []map[string]interface{} {
	blocks := visionmedia.NormalizeContentBlocks(content)
	if len(blocks) == 0 {
		return nil
	}
	images := make([]map[string]interface{}, 0, len(blocks))
	for _, block := range blocks {
		if converted, ok := toResponsesImageContentBlock(block); ok {
			images = append(images, converted)
		}
	}
	return images
}

// responsesToolOutput 从已存响应项提取工具输出文本（无 is_error 信息）。
func responsesToolOutput(content interface{}) string {
	return converters.ToolResultText(content)
}

// claudeOutputFormatSchema 提取 Claude output_config.format 的 JSON Schema。
func claudeOutputFormatSchema(outputConfig map[string]interface{}) (map[string]interface{}, bool) {
	if outputConfig == nil {
		return nil, false
	}
	format, ok := outputConfig["format"].(map[string]interface{})
	if !ok {
		return nil, false
	}
	schema, ok := format["schema"]
	if !ok || schema == nil {
		return nil, false
	}
	name, _ := format["name"].(string)
	if strings.TrimSpace(name) == "" {
		name = "response"
	}
	return map[string]interface{}{
		"type":   "json_schema",
		"name":   name,
		"schema": schema,
		"strict": true,
	}, true
}

// claudeDisablesParallelTools 读取 Claude tool_choice.disable_parallel_tool_use。
func claudeDisablesParallelTools(toolChoice interface{}) bool {
	choice, ok := toolChoice.(map[string]interface{})
	if !ok {
		return false
	}
	disabled, _ := choice["disable_parallel_tool_use"].(bool)
	return disabled
}

func toResponsesImageContentBlock(block map[string]interface{}) (map[string]interface{}, bool) {
	imageBlock, ok := visionmedia.ToOpenAIImageContentBlock(block)
	if !ok {
		return nil, false
	}
	imageURL, ok := imageBlock["image_url"].(map[string]interface{})
	if !ok {
		return nil, false
	}
	url, _ := imageURL["url"].(string)
	if url == "" {
		return nil, false
	}
	return map[string]interface{}{
		"type":      "input_image",
		"image_url": url,
	}, true
}

func claudeToolChoiceToResponses(raw interface{}) interface{} {
	if raw == nil {
		return nil
	}
	if value, ok := raw.(string); ok {
		switch value {
		case "auto", "none":
			return value
		case "any":
			return "required"
		default:
			return nil
		}
	}
	if obj, ok := raw.(map[string]interface{}); ok {
		typ, _ := obj["type"].(string)
		switch typ {
		case "auto", "none":
			return typ
		case "any":
			return "required"
		case "tool":
			return map[string]interface{}{"type": "function", "name": obj["name"]}
		}
	}
	return nil
}

func claudeReasoningToResponsesReasoning(req *types.ClaudeRequest) (interface{}, error) {
	effort, err := resolveClaudeReasoningEffort(req)
	if err != nil {
		return nil, err
	}
	if effort != "" {
		return map[string]interface{}{"effort": effort}, nil
	}
	return nil, nil
}
func resolveClaudeReasoningEffort(req *types.ClaudeRequest) (string, error) {
	cfg, err := converters.ExtractReasoningFromClaude(req)
	return cfg.Effort, err
}
