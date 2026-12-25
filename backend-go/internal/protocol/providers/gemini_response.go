package providers

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

// ConvertToClaudeResponse 转换为 Claude 响应
func (p *GeminiProvider) ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error) {
	if !gjson.ValidBytes(providerResp.Body) {
		return nil, fmt.Errorf("%w：上游 gemini 响应不是有效 JSON 对象", codec.ErrInvalidResponse)
	}
	root := gjson.ParseBytes(providerResp.Body)
	if err := contract.ValidateResponseResult("gemini", root); err != nil {
		return nil, err
	}
	var geminiResp map[string]interface{}
	if err := json.Unmarshal(providerResp.Body, &geminiResp); err != nil {
		return nil, err
	}

	claudeResp := newClaudeResponse()

	// 完整响应已通过公共契约校验，候选结构不再用空成功响应兜底。
	candidates := geminiResp["candidates"].([]interface{})
	candidate := candidates[0].(map[string]interface{})
	finishReason, _ := candidate["finishReason"].(string)
	stopReason, err := geminiStopReasonFromFinish(finishReason, false)
	if err != nil {
		return nil, err
	}
	claudeResp.StopReason = stopReason

	// 安全拒绝可不带正文，仍要处理终态与用量。
	content, _ := candidate["content"].(map[string]interface{})
	parts, _ := content["parts"].([]interface{})
	if err := preserveGeminiToolArgumentsResult(root, parts); err != nil {
		return nil, err
	}

	rectifyGeminiFunctionCallIDs(parts)
	shadowTurn := buildGeminiShadowTurnFromParts(parts)
	if geminiShadowTurnHasParts(shadowTurn) && p.persistShadow != nil {
		if err := p.persistShadow(shadowTurn); err != nil {
			return nil, err
		}
	}

	textParts := make([]string, 0)
	toolUseParts := make([]types.ClaudeContent, 0)

	// 处理各个部分
	for _, p := range parts {
		part, ok := p.(map[string]interface{})
		if !ok {
			continue
		}

		if isGeminiThoughtPart(part) {
			continue
		}

		// 文本内容
		if text, ok := part["text"].(string); ok {
			textParts = append(textParts, text)
		}

		// 函数调用
		if fc, ok := part["functionCall"].(map[string]interface{}); ok {
			name, _ := fc["name"].(string)
			args := fc["args"]
			id, _ := fc["id"].(string)

			toolUseParts = append(toolUseParts, types.ClaudeContent{
				Type:  "tool_use",
				ID:    id,
				Name:  name,
				Input: args,
			})
		}
	}
	if len(textParts) > 0 {
		claudeResp.Content = append(claudeResp.Content, types.ClaudeContent{
			Type: "text",
			Text: strings.Join(textParts, ""),
		})
	}
	claudeResp.Content = append(claudeResp.Content, toolUseParts...)

	// 只有正常结束才能改为工具交付；工具内容不能掩盖截断或审核拒绝。
	if claudeResp.StopReason == "end_turn" && len(toolUseParts) > 0 {
		claudeResp.StopReason = "tool_use"
	}

	var usage geminiUsageState
	usage.captureUsageGJSON(root.Get("usageMetadata"))
	if usage.usageSeen {
		claudeResp.Usage = &types.Usage{
			InputTokens: usage.usageInput, InputTotalTokens: usage.usageInputTotal,
			OutputTokens: usage.usageOutput, CacheReadInputTokens: usage.usageCacheRead,
		}
		if usage.usageThoughts > 0 {
			claudeResp.Usage.OutputTokensDetails = &types.ClaudeOutputTokensDetails{ThinkingTokens: usage.usageThoughts}
		}
	}

	return claudeResp, nil
}

func preserveGeminiToolArgumentsResult(root gjson.Result, parts []interface{}) error {
	if len(parts) == 0 {
		return nil
	}
	var preserveErr error
	i := 0
	root.Get("candidates.0.content.parts").ForEach(func(_, rawPart gjson.Result) bool {
		if i >= len(parts) {
			return false
		}
		idx := i
		i++
		rawArgs := rawPart.Get("functionCall.args")
		if !rawArgs.Exists() {
			return true
		}
		part, ok := parts[idx].(map[string]interface{})
		if !ok {
			preserveErr = fmt.Errorf("Gemini 内容块必须是对象")
			return false
		}
		call, ok := part["functionCall"].(map[string]interface{})
		if !ok {
			preserveErr = fmt.Errorf("Gemini functionCall 必须是对象")
			return false
		}
		name, _ := call["name"].(string)
		args, err := contract.Arguments(rawArgs.Raw, name)
		if err != nil {
			preserveErr = err
			return false
		}
		call["args"] = args
		return true
	})
	return preserveErr
}

// Gemini 的 MAX_TOKENS 必须在工具交付前判断，流式与非流式共用同一映射。
func geminiStopReasonFromFinish(finishReason string, hasToolCall bool) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(finishReason))
	if normalized == "" {
		return "", nil
	}
	if normalized == "LENGTH" {
		normalized = "MAX_TOKENS"
	}
	completion, err := contract.Finish("gemini", normalized)
	if err != nil {
		// 保持非流式路径原有的错误分类，不把未知终态标成协议转换错误。
		return "", fmt.Errorf("Gemini 响应未正常完成，finishReason=%q", finishReason)
	}
	if completion.Status == "completed" && hasToolCall {
		return "tool_use", nil
	}
	return completion.ClaudeStopReason(false), nil
}
