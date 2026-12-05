package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/types"
	"io"
	"net/http"
	"strings"
)

// ResponsesProvider Responses API 提供商
type ResponsesProvider struct {
	SessionManager ResponseSessions
}

// BuildRequest 以显式输入构造 Responses 上游请求（不依赖 Gin）。
// 转换产物经 RequestOutcome 返回（错误路径同样返回部分产物供调用方消费）。
func (p *ResponsesProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	outcome := &RequestOutcome{OriginalBody: input.Body}

	// 根据 Responses 上游协议转换请求体
	var converted responsesUpstreamBody
	var err error
	if upstream.ServiceType == converters.ResponsesUpstreamResponses {
		converted, err = p.buildNativeResponsesBody(input, upstream, apiKey, outcome)
	} else {
		converted, err = p.buildConvertedResponsesBody(input, upstream, outcome)
	}
	if err != nil {
		return outcome, err
	}
	reqBody, targetModel, isStream := converted.body, converted.model, converted.stream

	// 构建 HTTP 请求
	targetURL := p.buildTargetURLWithModel(upstream, targetModel, isStream)
	req, err := http.NewRequestWithContext(input.Ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return outcome, err
	}

	// 设置请求头（透明代理）
	// 使用统一的头部处理逻辑，保留客户端的大部分 headers
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(input.Header, req.URL.Host)

	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, upstream.ServiceType, compatibility, identity)
	if compatibility {
		upstreamreq.SeedDisguiseSession(req.Header, input.ConversationID, identity)
		reqBody = upstreamreq.ApplyDisguisedIdentity(
			req.Header,
			reqBody,
			identity,
			upstreamreq.BodyFormatForServiceType(upstream.ServiceType),
			isStream,
		)
	}
	// 伪装会改写正文；首次发送、Content-Length 和失败重试必须使用同一份最终载荷。
	req.Body = io.NopCloser(bytes.NewReader(reqBody))
	req.ContentLength = int64(len(reqBody))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(reqBody)), nil }
	req.Header.Del("Content-Length")

	// 根据 ServiceType 设置对应的认证头（会覆盖客户端的认证头）
	switch upstream.ServiceType {
	case "gemini":
		// 只有 Gemini 使用特殊的认证头
		upstreamreq.SetGeminiAuthenticationHeader(req.Header, apiKey)
	default:
		// claude, responses, openai 等都使用 Authorization: Bearer
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	}

	// 确保 Content-Type 正确
	req.Header.Set("Content-Type", "application/json")

	outcome.Request = req
	return outcome, nil
}

// responsesUpstreamBody 是转换后发往上游的请求体及其路由信息。
type responsesUpstreamBody struct {
	body   []byte
	model  string
	stream bool
}

// buildNativeResponsesBody 处理上游同为 Responses 协议的透传转换。
func (p *ResponsesProvider) buildNativeResponsesBody(input RequestInput, upstream *conversion.ConversionOptions, apiKey string, outcome *RequestOutcome) (responsesUpstreamBody, error) {
	bodyBytes := input.Body
	responsesReq, err := types.ParseResponsesRequestEnvelope(bodyBytes)
	if err != nil {
		return responsesUpstreamBody{}, &types.InvalidRequestError{Err: fmt.Errorf("解析 Responses 请求失败: %w", err)}
	}
	model := upstream.ResolveModel(responsesReq.Model)
	isStream := converters.ResponsesRequestStream(bodyBytes)
	historyBoundary := responsesRequestStartsNewHistoryBoundary(&responsesReq)
	effectiveRequest := responsesReq
	effectiveBody := bodyBytes
	if historyBoundary {
		outcome.HistoryBoundary = true
		outcome.PreviousIDDropped = true
		effectiveRequest.PreviousResponseID = ""
		effectiveBody, err = removeResponsesPreviousResponseID(bodyBytes)
		if err != nil {
			return responsesUpstreamBody{}, err
		}
	}
	sess := input.ResponseSession
	if sess == nil && p.SessionManager != nil && strings.TrimSpace(effectiveRequest.PreviousResponseID) != "" {
		sess, err = p.SessionManager.GetOrCreateSessionForConversation(input.Ctx, effectiveRequest.PreviousResponseID, input.ConversationID)
		if err != nil {
			return responsesUpstreamBody{}, fmt.Errorf("获取 Responses 透传会话失败: %w", err)
		}
	}
	owner := upstream.RequestIdentity(apiKey).Fingerprint()
	restoredBody, restored, restoreErr := restoreNativeResponseHistory(input.Ctx, p.SessionManager, sess, &effectiveRequest, effectiveBody, owner)
	if restoreErr != nil {
		return responsesUpstreamBody{}, restoreErr
	}
	if restored {
		effectiveBody = restoredBody
		outcome.PreviousIDDropped = true
		// 仅切换服务端链，本地历史继续合并；不能用客户端后缀替换完整会话。
		sess = nil
	}
	reqBody, err := converters.ConvertResponsesRequestToUpstream(upstream.ServiceType, model, effectiveBody, isStream, sess, &effectiveRequest, upstream)
	if err != nil {
		return responsesUpstreamBody{}, err
	}
	if !restored &&
		strings.TrimSpace(responsesReq.PreviousResponseID) != "" &&
		gjson.GetBytes(reqBody, "previous_response_id").String() == "" {
		outcome.PreviousIDDropped = true
		outcome.HistoryBoundary = true
	}
	return responsesUpstreamBody{body: reqBody, model: model, stream: isStream}, nil
}

// buildConvertedResponsesBody 借助本地会话把 Responses 请求转换为其他上游协议。
func (p *ResponsesProvider) buildConvertedResponsesBody(input RequestInput, upstream *conversion.ConversionOptions, outcome *RequestOutcome) (responsesUpstreamBody, error) {
	bodyBytes := input.Body
	var responsesReq types.ResponsesRequest
	if err := json.Unmarshal(bodyBytes, &responsesReq); err != nil {
		return responsesUpstreamBody{}, &types.InvalidRequestError{Err: fmt.Errorf("解析 Responses 请求失败: %w", err)}
	}

	var err error
	historyBoundary := responsesRequestStartsNewHistoryBoundary(&responsesReq)
	effectiveRequest := responsesReq
	effectiveBody := bodyBytes
	if historyBoundary {
		outcome.HistoryBoundary = true
		outcome.PreviousIDDropped = true
		effectiveRequest.PreviousResponseID = ""
		effectiveBody, err = removeResponsesPreviousResponseID(bodyBytes)
		if err != nil {
			return responsesUpstreamBody{}, err
		}
	}
	// 获取或创建会话
	sess := input.ResponseSession
	if p.SessionManager == nil {
		return responsesUpstreamBody{}, fmt.Errorf("Responses 会话管理器未初始化")
	}
	if sess == nil {
		sess, err = p.SessionManager.GetOrCreateSessionForConversation(input.Ctx, effectiveRequest.PreviousResponseID, input.ConversationID)
		if err != nil {
			return responsesUpstreamBody{}, fmt.Errorf("获取会话失败: %w", err)
		}
	}
	if historyBoundary {
		// 当前 input 已经是客户端提供的新历史根；旧 session 只用于
		// 响应完成后替换本地状态，不能参与本次上游请求转换。
		sess = nil
	}

	if err := validateResponseHistoryBoundary(sess, effectiveRequest.PreviousResponseID); err != nil {
		return responsesUpstreamBody{}, err
	}

	// 模型重定向
	effectiveRequest.Model = upstream.ResolveModel(effectiveRequest.Model)

	reqBody, err := converters.ConvertResponsesRequestToUpstream(upstream.ServiceType, effectiveRequest.Model, effectiveBody, effectiveRequest.Stream, sess, &effectiveRequest, upstream)
	if err != nil {
		return responsesUpstreamBody{}, err
	}
	outcome.ResponseTools, err = converters.NewResponseToolContext(&effectiveRequest, sess)
	if err != nil {
		return responsesUpstreamBody{}, err
	}
	return responsesUpstreamBody{body: reqBody, model: effectiveRequest.Model, stream: responsesReq.Stream}, nil
}

func responsesRequestStartsNewHistoryBoundary(req *types.ResponsesRequest) bool {
	if req == nil {
		return false
	}
	return respitems.ResponsesItemsContainCompactionFromInput(req.Input)
}

func removeResponsesPreviousResponseID(bodyBytes []byte) ([]byte, error) {
	if !gjson.GetBytes(bodyBytes, "previous_response_id").Exists() {
		return bodyBytes, nil
	}
	trimmed, err := sjson.DeleteBytes(bodyBytes, "previous_response_id")
	if err != nil {
		return nil, fmt.Errorf("删除 Responses previous_response_id 失败: %w", err)
	}
	return trimmed, nil
}

func (p *ResponsesProvider) buildTargetURLWithModel(upstream *conversion.ConversionOptions, model string, stream bool) string {
	// 根据 ServiceType 确定端点路径
	var endpoint string
	switch upstream.ServiceType {
	case "responses":
		endpoint = "/responses"
	case "claude":
		endpoint = "/messages"
	case "gemini":
		if model == "" {
			model = "gemini-pro"
		}
		action := "generateContent"
		if stream {
			action = "streamGenerateContent?alt=sse"
		}
		endpoint = fmt.Sprintf("/models/%s:%s", model, action)
	default:
		endpoint = "/chat/completions"
	}

	// "#"后缀与版本前缀约定见 upstreamreq.BuildUpstreamURL
	return upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", endpoint, upstream.UseFullURL)
}

// ConvertToClaudeResponse 将上游响应转换为 Responses 格式（实际上不再需要 Claude 格式）
func (p *ResponsesProvider) ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error) {
	// 这个方法在 ResponsesHandler 中不会被调用，这里提供兼容性实现
	return nil, fmt.Errorf("ResponsesProvider 不支持 ConvertToClaudeResponse")
}

// ConvertToResponsesResponse 将上游响应转换为 Responses 格式
func (p *ResponsesProvider) ConvertToResponsesResponse(
	providerResp *types.ProviderResponse,
	upstreamType string,
	sessionID string,
) (*types.ResponsesResponse, error) {
	return converters.ConvertUpstreamResponseToResponses(upstreamType, nil, providerResp.Body, sessionID)
}

// HandleStreamResponseCtx 处理流式响应（暂不实现）
func (p *ResponsesProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	return nil, nil, fmt.Errorf("Responses Provider 暂不支持流式响应")
}
