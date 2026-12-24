package providers

import (
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
)

// OpenAIProvider OpenAI 提供商
type OpenAIProvider struct {
	streamInputTotal
	cacheLease             *CacheLease
	reasoningCache         *ReasoningCache
	hideReasoning          bool
	parseEmbeddedReasoning bool
	reasoningScope         string
}

// BuildRequest 以显式输入构造 OpenAI Chat 请求（不依赖 HTTP 框架）。
func (p *OpenAIProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	p.cacheLease = CacheLeaseFrom(input.Ctx)
	p.reasoningCache = input.ReasoningCache
	originalBodyBytes := input.Body
	if err := converters.ValidateClaudeConversion(input.Body, "openai"); err != nil {
		return nil, err
	}
	if err := conversion.ValidateConversionReasoning(upstream); err != nil {
		return nil, err
	}
	p.hideReasoning = upstream.ReasoningOutputMode == "hide"
	p.parseEmbeddedReasoning = upstream.ParseEmbeddedReasoning

	var claudeReq types.ClaudeRequest
	if err := json.Unmarshal(originalBodyBytes, &claudeReq); err != nil {
		return nil, fmt.Errorf("解析Claude请求体失败: %w", err)
	}
	p.reasoningScope = ReasoningCacheScope(input.ConversationID, upstream, claudeReq.Model)
	messages, err := p.convertMessages(&claudeReq, upstream.RequireReasoningContent)
	if err != nil {
		return nil, err
	}

	// Chat 推理模型要求将 reasoning_content 原样随 assistant 历史消息回传。
	// 因此所有客户端统一保留历史 thinking，避免严格上游在下一轮拒绝请求。

	openaiReq := &types.OpenAIRequest{
		Model:       upstream.ResolveModel(claudeReq.Model),
		Messages:    messages,
		Stream:      claudeReq.Stream,
		Temperature: claudeReq.Temperature,
	}
	// top_p / stop_sequences：与 temperature 同级的采样参数直传
	//（cc-switch transform.rs 同映射；0 值/空数组省略避免触发部分网关的严格校验）。
	if claudeReq.TopP != nil {
		openaiReq.TopP = claudeReq.TopP
	}
	if len(claudeReq.StopSequences) > 0 {
		openaiReq.Stop = claudeReq.StopSequences
	}
	if claudeReq.Stream {
		openaiReq.StreamOptions = map[string]interface{}{"include_usage": true}
	}

	// 只发送一个 token 限制字段，避免部分 OpenAI 兼容网关因同时收到
	// max_tokens 和 max_completion_tokens 而返回 invalid_request。
	p.applyTokenLimit(openaiReq, &claudeReq, upstream)

	// 转换工具
	if len(claudeReq.Tools) > 0 {
		openaiReq.Tools = p.convertTools(claudeReq.Tools)
	}

	// 转换 tool_choice
	openaiReq.ToolChoice = p.convertToolChoice(claudeReq.ToolChoice)
	if len(openaiReq.Tools) == 0 {
		openaiReq.ToolChoice = nil
	}
	// disable_parallel_tool_use → parallel_tool_calls=false。
	if claudeDisablesParallelTools(claudeReq.ToolChoice) {
		disabled := false
		openaiReq.ParallelToolCalls = &disabled
	}
	// output_config.format → response_format（JSON Schema 结构化输出）。
	if format, ok := claudeOutputFormatSchema(claudeReq.OutputConfig); ok {
		openaiReq.ResponseFormat = map[string]interface{}{
			"type": "json_schema",
			"json_schema": map[string]interface{}{
				"name":   format["name"],
				"schema": format["schema"],
				"strict": true,
			},
		}
	}

	// 转换 thinking / output_config.effort → reasoning_effort
	// "auto" 在 OpenAI Chat Completions 无等价字段：省略即交由上游默认策略，避免硬塞无效值触发 400。
	if effort, err := resolveClaudeReasoningEffort(&claudeReq); err != nil {
		return nil, err
	} else if effort != "" && effort != "auto" {
		openaiReq.ReasoningEffort = effort
	}
	// 稳定 prompt_cache_key：提升 OpenAI/兼容网关的缓存亲和；不支持端通常忽略。
	if !upstream.DisablePromptCacheKey {
		key, err := buildClaudeChatPromptCacheKey(&claudeReq, upstream, openaiReq.Model)
		if err != nil {
			return nil, err
		}
		openaiReq.PromptCacheKey = key
	}
	// --- 转换逻辑结束 ---

	reqBodyBytes, err := json.Marshal(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("序列化OpenAI请求体失败: %w", err)
	}

	// 构建URL（"#"后缀与版本前缀约定见 upstreamreq.BuildUpstreamURL）
	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/chat/completions", upstream.UseFullURL)

	return buildMessagesConversionRequest(input, upstream, url, "openai", reqBodyBytes, apiKey, claudeReq.Stream)
}
