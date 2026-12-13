// OpenAI 非流式响应与思考内容转换。
package providers

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

// ConvertToClaudeResponse 转换为 Claude 响应
func (p *OpenAIProvider) ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error) {
	if !gjson.ValidBytes(providerResp.Body) {
		return nil, fmt.Errorf("上游 openai 响应 不是有效 JSON 对象")
	}
	root := gjson.ParseBytes(providerResp.Body)
	// 少数 OpenAI 兼容网关会接受 Chat Completions 请求却返回 Responses
	// 结构。先识别这类成功响应，避免图片理解层因没有 choices 而丢失结果。
	if root.IsObject() {
		output := root.Get("output")
		choices := root.Get("choices")
		if output.Exists() && output.Type != gjson.Null &&
			(!choices.Exists() || choices.Type == gjson.Null || (choices.IsArray() && !choices.Get("0").Exists())) {
			var responsesResp types.ResponsesResponse
			if err := json.Unmarshal(providerResp.Body, &responsesResp); err != nil {
				return nil, err
			}
			return responsesResponseToClaude(&responsesResp)
		}
	}
	if err := contract.ValidateResponseResult("openai", root); err != nil {
		return nil, err
	}

	var openaiResp types.OpenAIResponse
	if err := json.Unmarshal(providerResp.Body, &openaiResp); err != nil {
		return nil, err
	}
	if len(openaiResp.Choices) > 0 && openaiResp.Choices[0].Message.ReasoningContent == "" {
		openaiResp.Choices[0].Message.ReasoningContent = extractOpenAIReasoningContentGJSON(root.Get("choices.0.message"))
	}
	usageDetails := parseOpenAIUsageDetailsGJSON(root.Get("usage"))

	claudeResp := newClaudeResponse()

	if len(openaiResp.Choices) > 0 {
		choice := openaiResp.Choices[0]
		msg := choice.Message
		visibleContent := ""
		thinkingContent := ""
		if content, ok := msg.Content.(string); ok {
			visibleContent = content
			var embeddedReasoning string
			if p.parseEmbeddedReasoning {
				var err error
				visibleContent, embeddedReasoning, err = splitEmbeddedReasoning(content)
				if err != nil {
					return nil, err
				}
			}
			thinkingContent = msg.ReasoningContent
			if thinkingContent == "" {
				thinkingContent = embeddedReasoning
			}
		} else {
			thinkingContent = msg.ReasoningContent
		}

		// 正文与推理属于独立字段，不能仅凭相同内容或前缀推断正文是重复推理。

		// d70d8be 的隐藏行为改为显式 hide 模式；默认独立保留思考，不污染正文。
		if thinkingContent != "" {
			cacheMessage := msg
			cacheMessage.Content = visibleContent
			p.cacheLease.Store(func() { storeReasoningForAssistantMessage(cacheMessage, thinkingContent, p.reasoningScope) })
			if !p.hideReasoning {
				claudeResp.Content = append(claudeResp.Content, types.ClaudeContent{
					Type:     "thinking",
					Thinking: thinkingContent,
				})
			}
		}

		// 添加文本内容
		if visibleContent != "" {
			claudeResp.Content = append(claudeResp.Content, types.ClaudeContent{
				Type: "text",
				Text: visibleContent,
			})
		}

		// 添加工具调用
		for _, toolCall := range msg.ToolCalls {
			input, err := contract.Arguments(toolCall.Function.Arguments, toolCall.ID)
			if err != nil {
				return nil, err
			}

			claudeResp.Content = append(claudeResp.Content, types.ClaudeContent{
				Type:  "tool_use",
				ID:    toolCall.ID,
				Name:  toolCall.Function.Name,
				Input: input,
			})
		}

		// 设置停止原因
		completion, err := contract.Finish("openai", choice.FinishReason)
		if err != nil {
			return nil, err
		}
		claudeResp.StopReason = completion.ClaudeStopReason(len(msg.ToolCalls) > 0)
	}

	// 添加使用统计
	if openaiResp.Usage != nil {
		normalizedUsage := normalizeOpenAIUsage(openaiResp.Usage, usageDetails)

		claudeResp.Usage = &types.Usage{
			InputTotalTokens:           normalizedUsage.InputTotalTokens,
			UnattributedCacheInput:     normalizedUsage.UnattributedCacheInput,
			InputTokens:                normalizedUsage.InputTokens,
			OutputTokens:               normalizedUsage.OutputTokens,
			CacheCreationInputTokens:   normalizedUsage.CacheCreationInputTokens,
			CacheReadInputTokens:       normalizedUsage.CacheReadInputTokens,
			CacheCreation5mInputTokens: normalizedUsage.CacheCreation5mInputTokens,
			CacheCreation1hInputTokens: normalizedUsage.CacheCreation1hInputTokens,
			CacheTTL:                   normalizedUsage.CacheTTL,
		}
	}

	return claudeResp, nil
}

func generateID() string {
	return fmt.Sprintf("msg_%d", time.Now().UnixNano())
}

func newClaudeResponse() *types.ClaudeResponse {
	return &types.ClaudeResponse{
		ID:      generateID(),
		Type:    "message",
		Role:    "assistant",
		Content: []types.ClaudeContent{},
	}
}

var openAIReasoningFieldKeys = [...]string{"reasoning_content", "reasoning", "thinking"}

// extractOpenAIReasoningContent 兼容部分 Chat 网关使用的非标准推理字段。
// 对外仍统一发送 reasoning_content，满足严格渠道的历史消息校验。
func extractOpenAIReasoningContent(fields map[string]interface{}) string {
	for _, key := range openAIReasoningFieldKeys {
		if value, ok := fields[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func extractOpenAIReasoningContentGJSON(delta gjson.Result) string {
	for _, key := range openAIReasoningFieldKeys {
		if v := delta.Get(key); v.Type == gjson.String && v.Str != "" {
			return v.Str
		}
	}
	return ""
}

// splitEmbeddedReasoning 解析渠道明确使用的嵌入思考格式；未闭合时显式报错。
func splitEmbeddedReasoning(content string) (visible, reasoning string, err error) {
	visibleBuilder := strings.Builder{}
	reasoningBuilder := strings.Builder{}
	parser := embeddedReasoningParser{}
	parts := parser.feed(content)
	tail, err := parser.finish()
	if err != nil {
		return "", "", err
	}
	for _, part := range append(parts, tail...) {
		if part.thinking {
			reasoningBuilder.WriteString(part.text)
		} else {
			visibleBuilder.WriteString(part.text)
		}
	}
	return visibleBuilder.String(), reasoningBuilder.String(), nil
}

func populateOpenAIReasoningContent(response *types.OpenAIResponse, body []byte) {
	if response == nil || len(response.Choices) == 0 {
		return
	}
	var envelope struct {
		Choices []struct {
			Message map[string]interface{} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return
	}
	for index := range response.Choices {
		if response.Choices[index].Message.ReasoningContent != "" || index >= len(envelope.Choices) {
			continue
		}
		response.Choices[index].Message.ReasoningContent = extractOpenAIReasoningContent(envelope.Choices[index].Message)
	}
}
