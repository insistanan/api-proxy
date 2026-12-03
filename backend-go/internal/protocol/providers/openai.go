package providers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
)

// OpenAIProvider OpenAI 提供商
type OpenAIProvider struct {
	cacheLease             *conversation.RequestLease
	hideReasoning          bool
	parseEmbeddedReasoning bool
	reasoningScope         string
}

// ConvertToProviderRequest 转换为 OpenAI 请求。
// 解析入站请求后交给 BuildRequest。
func (p *OpenAIProvider) ConvertToProviderRequest(c *gin.Context, upstream *config.UpstreamConfig, apiKey string) (*http.Request, []byte, error) {
	originalBodyBytes, err := upstreamreq.ReadBufferedBody(c.Request)
	if err != nil {
		return nil, nil, fmt.Errorf("读取请求体失败: %w", err)
	}

	outcome, err := p.BuildRequest(RequestInput{
		Ctx:            c.Request.Context(),
		Method:         http.MethodPost,
		Path:           "/v1/chat/completions",
		Header:         c.Request.Header,
		Body:           originalBodyBytes,
		ConversationID: c.GetString(upstreamreq.ContextKeyConversationUserID),
	}, upstream, apiKey)
	if err != nil {
		return nil, originalBodyBytes, err
	}
	return outcome.Request, outcome.OriginalBody, nil
}

// BuildRequest 以显式输入构造 OpenAI Chat 请求（不依赖 Gin）。
func (p *OpenAIProvider) buildRequest(input RequestInput, upstream *config.UpstreamConfig, apiKey string) (*RequestOutcome, error) {
	p.cacheLease = conversation.RequestLeaseFrom(input.Ctx)
	originalBodyBytes := input.Body
	if err := converters.ValidateClaudeConversion(input.Body, "openai"); err != nil {
		return nil, err
	}
	if err := config.ValidateReasoningOptions(upstream); err != nil {
		return nil, err
	}
	p.hideReasoning = upstream != nil && upstream.ReasoningOutputMode == "hide"
	p.parseEmbeddedReasoning = upstream != nil && upstream.ParseEmbeddedReasoning

	var claudeReq types.ClaudeRequest
	if err := json.Unmarshal(originalBodyBytes, &claudeReq); err != nil {
		return nil, fmt.Errorf("解析Claude请求体失败: %w", err)
	}
	p.reasoningScope = ReasoningCacheScope(input.ConversationID, upstream, claudeReq.Model)
	messages, err := p.convertMessages(&claudeReq, upstream != nil && upstream.RequireReasoningContent)
	if err != nil {
		return nil, err
	}

	// Chat 推理模型要求将 reasoning_content 原样随 assistant 历史消息回传。
	// 因此所有客户端统一保留历史 thinking，避免严格上游在下一轮拒绝请求。

	openaiReq := &types.OpenAIRequest{
		Model:       config.ResolveUpstreamModel(claudeReq.Model, upstream),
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
	if upstream == nil || !upstream.DisablePromptCacheKey {
		openaiReq.PromptCacheKey = buildClaudeChatPromptCacheKey(&claudeReq, upstream, openaiReq.Model)
	}
	// --- 转换逻辑结束 ---

	reqBodyBytes, err := json.Marshal(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("序列化OpenAI请求体失败: %w", err)
	}

	// 构建URL（"#"后缀与版本前缀约定见 upstreamreq.BuildUpstreamURL）
	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/chat/completions", upstream.UseFullURL)

	req, err := http.NewRequestWithContext(input.Ctx, http.MethodPost, url, bytes.NewReader(reqBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("创建OpenAI请求失败: %w", err)
	}

	// 使用统一的头部处理逻辑（透明代理）
	// 保留客户端的大部分 headers，只移除/替换必要的认证和代理相关 headers
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(input.Header, req.URL.Host)

	// 删除开发测试注入的客户端请求头，避免上游严格验证报错。
	req.Header.Del("X-Codex-Window-Id")
	req.Header.Del("X-Codex-Installation-Id")
	req.Header.Del("X-Request-Id")
	req.Header.Del("X-Codex-Turn-Metadata")
	req.Header.Del("X-Claude-Code-Session-Id")
	req.Header.Del("X-Stainless-Lang")
	req.Header.Del("X-Stainless-Runtime")
	req.Header.Del("X-Stainless-Runtime-Version")
	req.Header.Del("X-Stainless-Os")
	req.Header.Del("X-Stainless-Arch")
	req.Header.Del("X-Stainless-Package-Version")
	req.Header.Del("X-Stainless-Retry-Count")
	req.Header.Del("X-Stainless-Timeout")
	req.Header.Del("X-App")

	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, "openai", compatibility, identity)
	if compatibility {
		upstreamreq.SeedDisguiseSession(req.Header, input.ConversationID, identity)
		reqBodyBytes = upstreamreq.ApplyDisguisedIdentity(
			req.Header,
			reqBodyBytes,
			identity,
			upstreamreq.BodyFormatChat,
			claudeReq.Stream,
		)
		req.Body = io.NopCloser(bytes.NewReader(reqBodyBytes))
		req.ContentLength = int64(len(reqBodyBytes))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(reqBodyBytes)), nil }
		req.Header.Del("Content-Length")
	}
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)

	return &RequestOutcome{Request: req, OriginalBody: originalBodyBytes}, nil
}
