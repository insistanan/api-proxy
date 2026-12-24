package providers

import (
	"encoding/json"
	"fmt"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/types"
	"strings"
)

// ResponsesProvider Responses API 提供商
type ResponsesProvider struct {
	SessionManager ResponseSessions
}

// BuildRequest 以显式输入构造 Responses 上游请求（不依赖 HTTP 框架）。
// 转换产物经 RequestOutcome 返回（错误路径同样返回部分产物供调用方消费）。
func (p *ResponsesProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	outcome := &RequestOutcome{}

	// 根据 Responses 上游协议转换请求体
	converted, err := p.buildResponsesBody(input, upstream, apiKey, outcome)
	if err != nil {
		return outcome, err
	}
	targetURL := p.buildTargetURLWithModel(upstream, converted.model, converted.stream)
	outcome.Request, err = buildConversionRequest(input, upstream, targetURL, upstream.ServiceType, converted.body, apiKey, converted.stream, false)
	return outcome, err
}

// responsesUpstreamBody 是转换后发往上游的请求体及其路由信息。
type responsesUpstreamBody struct {
	body   []byte
	model  string
	stream bool
}

func decodeResponsesRequest(body []byte) (types.ResponsesRequest, error) {
	var req types.ResponsesRequest
	err := json.Unmarshal(body, &req)
	return req, err
}

// buildResponsesBody 共用历史根改写与转换，原生路径仍只解析 envelope。
func (p *ResponsesProvider) buildResponsesBody(input RequestInput, upstream *conversion.ConversionOptions, apiKey string, outcome *RequestOutcome) (responsesUpstreamBody, error) {
	native := upstream.ServiceType == converters.ResponsesUpstreamResponses
	var (
		req types.ResponsesRequest
		err error
	)
	if native && input.ResponsesEnvelope != nil {
		// 值拷贝后使用，不修改入口缓存的只读信封。
		req = *input.ResponsesEnvelope
	} else if native {
		req, err = types.ParseResponsesRequestEnvelope(input.Body)
	} else {
		req, err = decodeResponsesRequest(input.Body)
	}
	if err != nil {
		return responsesUpstreamBody{}, &types.InvalidRequestError{Err: fmt.Errorf("解析 Responses 请求失败: %w", err)}
	}
	model, stream := "", req.Stream
	if native {
		model = upstream.ResolveModel(req.Model)
	}
	previousID := req.PreviousResponseID
	body := input.Body
	historyBoundary := responsesRequestStartsNewHistoryBoundary(&req)
	if historyBoundary {
		outcome.HistoryBoundary = true
		outcome.PreviousIDDropped = true
		req.PreviousResponseID = ""
		body, err = removeResponsesPreviousResponseID(body)
		if err != nil {
			return responsesUpstreamBody{}, err
		}
	}
	sess := input.ResponseSession
	restored := false
	if native {
		if sess == nil && p.SessionManager != nil && strings.TrimSpace(req.PreviousResponseID) != "" {
			sess, err = p.SessionManager.GetOrCreateSessionForConversation(input.Ctx, req.PreviousResponseID, input.ConversationID)
			if err != nil {
				return responsesUpstreamBody{}, fmt.Errorf("获取 Responses 透传会话失败: %w", err)
			}
		}
		owner := upstream.RequestIdentity(apiKey).Fingerprint()
		body, restored, err = restoreNativeResponseHistory(input.Ctx, p.SessionManager, sess, &req, body, owner)
		if err != nil {
			return responsesUpstreamBody{}, err
		}
		if restored {
			outcome.PreviousIDDropped = true
			// 换上游只切断服务端链，恢复后的完整本地历史已在 body 中。
			sess = nil
		}
	} else {
		if p.SessionManager == nil {
			return responsesUpstreamBody{}, fmt.Errorf("Responses 会话管理器未初始化")
		}
		if sess == nil {
			sess, err = p.SessionManager.GetOrCreateSessionForConversation(input.Ctx, req.PreviousResponseID, input.ConversationID)
			if err != nil {
				return responsesUpstreamBody{}, fmt.Errorf("获取会话失败: %w", err)
			}
		}
		if historyBoundary {
			// 旧快照仍用于响应持久化，但不能追加到客户端给出的新历史根。
			sess = nil
		}
		if err := validateResponseHistoryBoundary(sess, req.PreviousResponseID); err != nil {
			return responsesUpstreamBody{}, err
		}
		req.Model = upstream.ResolveModel(req.Model)
		model = req.Model
	}
	body, err = converters.ConvertResponsesRequestToUpstream(upstream.ServiceType, model, body, stream, sess, &req, upstream)
	if err != nil {
		return responsesUpstreamBody{}, err
	}
	if native {
		if !restored && strings.TrimSpace(previousID) != "" && gjson.GetBytes(body, "previous_response_id").String() == "" {
			outcome.PreviousIDDropped = true
			outcome.HistoryBoundary = true
		}
	} else {
		outcome.ResponseTools, err = converters.NewResponseToolContext(&req, sess)
		if err != nil {
			return responsesUpstreamBody{}, err
		}
		model = req.Model
	}
	return responsesUpstreamBody{body: body, model: model, stream: stream}, nil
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
