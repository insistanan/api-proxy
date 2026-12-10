package converters

import (
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

// ResponsesToClaudeMessagesWithOptions converts Responses history+input to Claude messages.
// includeHistoryThinking materializes type=reasoning as assistant text; default false skips it.
// When session history exists and client input already replays the same prefix, avoid double-append.
func ResponsesToClaudeMessagesWithOptions(sess *types.Session, newInput interface{}, instructions string, includeHistoryThinking bool) ([]types.ClaudeMessage, string, error) {
	mergedItems, instructions, err := responsesMessagesAndSystem(sess, newInput, instructions, "Claude Messages")
	if err != nil {
		return nil, "", err
	}
	messages := make([]types.ClaudeMessage, 0, len(mergedItems))
	for _, item := range mergedItems {
		msg, err := responsesItemToClaudeMessageWithOptions(item, includeHistoryThinking)
		if err != nil {
			return nil, "", fmt.Errorf("转换 Responses item 失败: %w", err)
		}
		if msg != nil {
			messages = append(messages, *msg)
		}
	}

	return messages, instructions, nil
}

func responsesItemToClaudeMessageWithOptions(item types.ResponsesItem, includeHistoryThinking bool) (*types.ClaudeMessage, error) {
	switch item.Type {
	case "additional_tools":
		// 工具声明已合并到请求 tools，不应伪造成 developer 聊天消息。
		return nil, nil
	case "message", "text":
		contentBlocks := buildClaudeMessageContent(item.Content)
		if len(contentBlocks) == 0 {
			if item.Type == "text" {
				return nil, fmt.Errorf("text 类型的 content 不能为空")
			}
			return nil, nil
		}
		return &types.ClaudeMessage{
			Role:    normalizeResponsesMessageRole(item.Role),
			Content: contentBlocks,
		}, nil

	case "tool_call", "tool_result", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "tool_search_call", "tool_search_output":
		return responsesItemToClaudeToolMessage(item)

	case "reasoning":
		if !includeHistoryThinking {
			return nil, nil
		}
		text := ExtractResponsesReasoningText(item)
		if text == "" {
			return nil, nil
		}
		return &types.ClaudeMessage{
			Role: "assistant",
			Content: []map[string]interface{}{
				{"type": "text", "text": "[thinking]\n" + text},
			},
		}, nil

	default:
		return nil, fmt.Errorf("未知的 item type: %s", item.Type)
	}
}

// ============== Claude Response → Responses ==============

// ClaudeResponseToResponses 将 Claude 响应转换为 Responses 格式
func ClaudeResponseToResponses(claudeResp map[string]interface{}, sessionID string) (*types.ResponsesResponse, error) {
	// 提取字段
	model, _ := claudeResp["model"].(string)
	content, _ := claudeResp["content"].([]interface{})

	// 转换 output
	output := []types.ResponsesItem{}
	for _, c := range content {
		contentBlock, ok := c.(map[string]interface{})
		if !ok {
			continue
		}

		item, ok, err := claudeContentBlockToResponsesItem(contentBlock)
		if err != nil {
			return nil, err
		}
		if ok {
			output = append(output, item)
		}
	}

	// 提取 usage（使用统一入口自动检测格式）
	usage := ExtractUsageMetrics(claudeResp["usage"])
	status := "completed"
	if stopReason, _ := claudeResp["stop_reason"].(string); stopReason != "" {
		status = OpenAIFinishReasonToResponses(AnthropicStopReasonToOpenAI(stopReason))
	}

	// 生成 response ID
	responseID := generateResponseID()

	return &types.ResponsesResponse{
		ID:         responseID,
		Object:     "response",
		Model:      model,
		Output:     output,
		Status:     status,
		PreviousID: "", // 将在外部设置
		Usage:      usage,
	}, nil
}

// ============== Responses → OpenAI Chat ==============

// normalizeResponsesMessageRole 把 Responses 输入项角色转成 OpenAI Chat 角色。
// 先去首尾空白并小写；空串视为 user（Responses 允许省略 role）。
// developer 是 Responses 特有角色，Chat 端统一降为 system；无法识别的角色按 user 处理。
func normalizeResponsesMessageRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "", "user":
		return "user"
	case "assistant":
		return "assistant"
	case "system", "developer":
		return "system"
	case "tool":
		return "tool"
	default:
		return "user"
	}
}
