package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
)

// RequestInput 供 HTTP 入口、命令审核和图片理解共享请求构建，不依赖 HTTP 框架。
type RequestInput struct {
	// Ctx 取消与截止时间（对应入站请求的 context）。
	Ctx            context.Context
	Chains         ResponseChains
	GeminiShadows  *GeminiShadowStore
	ReasoningCache *ReasoningCache
	// Method / Path / RawQuery 入站请求的方法与目标
	// （透传类 provider 用 Path 推导上游 endpoint，如 "/v1/messages"）。
	Method   string
	Path     string
	RawQuery string
	// Header 入站请求头（透明代理与客户端伪装提取用）。
	Header http.Header
	// Body 入站请求体（Claude Messages 格式的 JSON）。
	Body []byte
	// Query 入站 URL 查询参数（如 conversation_id）。
	Query func(key string) string

	// ConversationID 是编排流程通过 registry 解析得到的内部会话 ID。
	// llmgate 和 visionlayer 的内部调用不记录会话，传入空串。
	ConversationID    string
	ResponseSession   *types.Session
	ResponsesEnvelope *types.ResponsesRequest
	// ClaudeRequest 只读，入口仅在 Body 与解析时是同一切片时传入。
	ClaudeRequest *types.ClaudeRequest
}

func (input RequestInput) messagesRequest() (*types.ClaudeRequest, error) {
	if input.ClaudeRequest != nil {
		return input.ClaudeRequest, nil
	}
	var request types.ClaudeRequest
	if err := json.Unmarshal(input.Body, &request); err != nil {
		return nil, fmt.Errorf("解析Claude请求体失败: %w", err)
	}
	return &request, nil
}

// RequestOutcome 返回构造后的上游请求及协议转换元数据。
// 调用方从返回值读取结果，无需从 HTTP 请求状态 获取转换状态。
type RequestOutcome struct {
	// Request 构造后的上游 http.Request（Header / Body / URL 已就绪）。
	Request *http.Request
	// ResponseTools 保存本次候选包含历史恢复结果的工具身份，供普通和流式回程共用。
	ResponseTools *converters.ResponseToolContext

	// 以下为 Responses 链的转换产物（其余协议为零值）：

	// PreviousIDDropped 表示转换器为避免服务端链与完整历史叠加而主动
	// 移除了 previous_response_id；响应出口不得再伪造旧 PreviousID 元数据。
	PreviousIDDropped bool
	// HistoryBoundary 表示当前 Responses input 已经成为新的本地历史根；
	// 非原生 Responses 转换器不能把旧 session 追加到它前面，响应持久化
	// 必须替换旧历史而不是按普通轮次合并。
	HistoryBoundary bool
}

// BuildUpstreamRequest 以显式输入构造上游请求。
// 调用方负责关闭失败时返回的 Request.Body（如有）。
func BuildUpstreamRequest(provider RequestBuilder, input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	if provider == nil {
		return nil, errNilProvider
	}
	return provider.BuildRequest(input, source, apiKey)
}

var errNilProvider = configError("provider 未初始化")

func configError(message string) error {
	return &buildRequestError{message: message}
}

type buildRequestError struct {
	message string
}

func (e *buildRequestError) Error() string { return e.message }

func buildMessagesConversionRequest(input RequestInput, upstream *conversion.ConversionOptions, targetURL, protocol string, body []byte, apiKey string, stream bool) (*RequestOutcome, error) {
	req, err := buildConversionRequest(input, upstream, targetURL, protocol, body, apiKey, stream, true)
	if err != nil {
		label := ""
		switch protocol {
		case "openai":
			label = "OpenAI"
		case "gemini":
			label = "Gemini"
		case "responses":
			label = "Responses"
		}
		return nil, fmt.Errorf("创建%s请求失败: %w", label, err)
	}
	return &RequestOutcome{Request: req}, nil
}

func buildConversionRequest(input RequestInput, upstream *conversion.ConversionOptions, targetURL, protocol string, body []byte, apiKey string, stream, fromMessages bool) (*http.Request, error) {
	req, err := http.NewRequestWithContext(input.Ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(input.Header, req.URL.Host)
	if fromMessages && protocol != "responses" {
		// Chat 与 Gemini 转换不转发 Messages 客户端或调试注入的身份字段。
		for _, name := range [...]string{
			"X-Codex-Window-Id", "X-Codex-Installation-Id", "X-Request-Id", "X-Codex-Turn-Metadata",
			"X-Claude-Code-Session-Id", "X-Stainless-Lang", "X-Stainless-Runtime", "X-Stainless-Runtime-Version",
			"X-Stainless-Os", "X-Stainless-Arch", "X-Stainless-Package-Version", "X-Stainless-Retry-Count",
			"X-Stainless-Timeout", "X-App",
		} {
			req.Header.Del(name)
		}
	}

	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, protocol, compatibility, identity)
	if compatibility && identity != upstreamreq.IdentityKindAntigravity {
		upstreamreq.SeedDisguiseSession(req.Header, input.ConversationID, identity)
		body, err = upstreamreq.ApplyDisguisedIdentity(req, body, identity, upstreamreq.BodyFormatForServiceType(protocol), stream)
		if err != nil {
			return nil, err
		}
	}
	if err := finalizeProviderBody(req, input, upstream, body, protocol, stream); err != nil {
		return nil, err
	}
	if protocol == "gemini" {
		upstreamreq.SetGeminiAuthenticationHeader(req.Header, apiKey)
	} else {
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	}
	if !fromMessages || protocol == "responses" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
