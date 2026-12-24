// Package responses 提供 Responses API 的处理器
package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// ErrEmptyStreamResponse 表示上游返回 HTTP 200，但没有产出任何 output。
var ErrEmptyStreamResponse = codec.ErrEmptyResponse

// Handler Responses API 代理处理器
// 支持多渠道调度：当配置多个渠道时自动启用。
// 请求骨架（认证/读体/会话观测/渠道分派/failover）复用 proxycore.RunProxyRequest，
// 协议差异经 ProtocolSpec 表达。
func Handler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	sessionManager *session.SessionManager,
	channelScheduler *scheduler.ChannelScheduler,
	contentSafetyPipelines ...*pipeline.Pipeline,
) http.HandlerFunc {
	return responsesHandler(envCfg, cfgManager, sessionManager, channelScheduler, false, contentSafetyPipelines...)
}

func responsesHandler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	sessionManager *session.SessionManager,
	channelScheduler *scheduler.ChannelScheduler,
	compact bool,
	contentSafetyPipelines ...*pipeline.Pipeline,
) http.HandlerFunc {
	contentSafetyPipeline := pipeline.ResolveContentSafetyPipeline(cfgManager, contentSafetyPipelines...)
	provider := &providers.ResponsesProvider{SessionManager: responseSessions(sessionManager)}

	spec := proxycore.ProtocolSpec{
		Kind:         scheduler.ChannelKindResponses,
		LogName:      "Responses",
		HookPipeline: contentSafetyPipeline,
		ParseRequest: func(core *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
			if len(body) == 0 {
				core.WriteError(http.StatusBadRequest, "INVALID_REQUEST_BODY", "Responses 请求体不能为空")
				return "", false, nil, false
			}
			responsesReq, err := parseResponsesEnvelopeCached(common.HTTPContext(core), body)
			if err != nil {
				core.WriteError(http.StatusBadRequest, "INVALID_REQUEST_BODY", fmt.Sprintf("解析 Responses 请求失败: %v", err))
				return "", false, nil, false
			}
			prompts, err := validateResponsesInput(responsesReq.Input)
			if err != nil && (!compact || responsesReq.Input != nil || responsesReq.PreviousResponseID == "") {
				core.WriteError(http.StatusBadRequest, "INVALID_REQUEST_BODY", fmt.Sprintf("解析 Responses input 失败: %v", err))
				return responsesReq.Model, false, nil, false
			}
			return responsesReq.Model, responsesReq.Stream, prompts, true
		},
		BuildUpstreamRequest: func(core *proxycore.ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
			c := common.HTTPContext(core)
			if err := beginResponsesTurn(c, sessionManager, body, core.State.ConversationID); err != nil {
				return nil, err
			}
			req, err := common.ConvertToProviderRequest(c, provider, up, apiKey)
			return req, err
		},
		RequestTimeoutOverride: func(body []byte) time.Duration {
			if isResponsesImageGenerationRequest(body) {
				return 10 * time.Minute
			}
			return 0
		},
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			c := common.HTTPContext(core)
			var responsesReq *types.ResponsesRequest
			if len(body) > 0 {
				var err error
				responsesReq, err = parseResponsesEnvelopeCached(c, body)
				if err != nil {
					return nil, fmt.Errorf("解析 Responses 请求失败: %w", err)
				}
			}
			return handleSuccess(c, resp, provider, up.ServiceType, envCfg, sessionManager, startTime, responsesReq, body)
		},
	}
	if compact {
		spec.BuildUpstreamRequest = func(core *proxycore.ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
			c := common.HTTPContext(core)
			return buildCompactRequest(c, up, apiKey, body, cfgManager, sessionManager, core.State.ConversationID)
		}
		spec.HandleSuccess = func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			c := common.HTTPContext(core)
			defer resp.Body.Close()
			return finishCompactResponse(c, resp, body, sessionManager, channelScheduler, core.State.ConversationID)
		}
	}
	return common.Handle(func(c *common.Context) {
		defer closeResponsesTurn(c)
		// 按请求读取实时设置，避免运行时切换模糊模式后路由闭包仍沿用旧值。
		reqSpec := spec
		reqSpec.AllowContentPolicyChannelFailover = cfgManager.GetFuzzyModeEnabledForProtocol("responses")
		common.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, reqSpec)
	})
}

// handleSuccess 处理成功的 Responses 响应
func handleSuccess(
	c *common.Context,
	resp *http.Response,
	provider *providers.ResponsesProvider,
	upstreamType string,
	envCfg *config.EnvConfig,
	sessionManager *session.SessionManager,
	startTime time.Time,
	originalReq *types.ResponsesRequest,
	originalRequestJSON []byte,
) (*types.Usage, error) {
	envCfg = common.RequestLogEnv(c, envCfg)
	defer resp.Body.Close()

	isStream := originalReq != nil && originalReq.Stream

	usageRequestJSON, err := prepareResponsesUsageRequestBody(
		originalRequestJSON,
		common.RequestState(c).HistoryBoundary,
	)
	if err != nil {
		return nil, err
	}

	if isStream {
		return handleStreamSuccess(responsesStreamInput{
			HTTP:                c,
			Resp:                resp,
			UpstreamType:        upstreamType,
			EnvConfig:           envCfg,
			SessionManager:      sessionManager,
			StartTime:           startTime,
			OriginalReq:         originalReq,
			OriginalRequestJSON: originalRequestJSON,
			UsageRequestJSON:    usageRequestJSON,
		})
	}

	// 非流式响应处理
	bodyBytes, err := common.ReadProxyJSON(c, resp, envCfg, startTime, scheduler.ChannelKindResponses, "Responses")
	if err != nil {
		return nil, err
	}

	responsesResp, err := converters.ConvertUpstreamResponseToResponses(upstreamType, originalRequestJSON, bodyBytes, "", common.ResponseToolsForRequest(c))
	if err != nil {
		common.WriteProxyError(c, scheduler.ChannelKindResponses, http.StatusInternalServerError, "RESPONSE_CONVERSION_FAILED", "无法转换上游响应")
		return nil, fmt.Errorf("%w: %w", codec.ErrResponseConversion, err)
	}

	// 先把用于指标的 usage 固化成上游原值快照——后续客户端补全/剥离/校正不应影响
	// 计费、熔断和性能画像使用的上游统计。
	metricsUsage := responsesResp.Usage.MetricsUsage()
	// Chat 转换后的 usage JSON 不带总量（json:"-" 字段不落事件），从上游原始回包补回。
	if metricsUsage.CacheReadInputTokens > 0 && metricsUsage.InputTotalTokens == 0 {
		if reported := reportedUpstreamUsage(upstreamType, bodyBytes); reported != nil {
			metricsUsage.UnattributedCacheInput = reported.UnattributedCacheInput
			metricsUsage.InputTotalTokens = reported.InputTotalTokens
		}
	}
	// 容量错误有时会以 HTTP 200 的空结果返回。重试时保留上游已经报告的用量。
	if responsesResp.Usage.OutputTokens == 0 {
		if proxycore.IsUpstreamModelCapacityError(bodyBytes) {
			return &metricsUsage, proxycore.NewRetrySameCandidateError(codec.ErrModelCapacity)
		}
		if len(responsesResp.Output) == 0 {
			return &metricsUsage, proxycore.NewRetrySameCandidateError(ErrEmptyStreamResponse)
		}
	}
	// 会话清理只使用上游原始 total_tokens；如果上游没有提供 total_tokens，
	// 在客户端副本补全后再采用 input+output 的有限回退。严重错报的校正值只
	// 服务于客户端压缩判断，不写入本地会话累计，避免启发式估算污染持久化状态。
	sessionTokens := responsesResp.Usage.TotalTokens
	// Token 补全逻辑只作用于客户端响应副本。
	patchResponsesUsage(responsesResp, usageRequestJSON, envCfg)
	if sessionTokens <= 0 {
		sessionTokens = responsesResp.Usage.TotalTokens
		if sessionTokens <= 0 {
			sessionTokens = responsesResp.Usage.InputTokens + responsesResp.Usage.OutputTokens
		}
	}
	// 累积式缓存量会干扰客户端压缩判断，计费仍用上方快照。
	if upstreamType == converters.ResponsesUpstreamResponses {
		stripAccumulatedCacheFromResponse(responsesResp, usageRequestJSON)
		responsesResp.Usage = correctedResponseUsage(responsesResp, usageRequestJSON, envCfg)
	}
	responseBody, err := codec.MarshalJSONNoEscape(responsesResp)
	if err != nil {
		return &metricsUsage, fmt.Errorf("序列化 Responses 响应失败: %w", err)
	}
	checkedBody, err := pipeline.RunAttachedPostResponseHooks(c.Request.Context(), common.ProxyContext(c), responseBody)
	if err != nil {
		return &metricsUsage, err
	}
	// 后置 Hook 未改写正文时跳过整包反序列化，直接复用已有结构体。
	bodyChanged := len(checkedBody) != len(responseBody) || (len(checkedBody) > 0 && &checkedBody[0] != &responseBody[0])
	if bodyChanged {
		if err := json.Unmarshal(checkedBody, responsesResp); err != nil {
			return &metricsUsage, fmt.Errorf("解析已还原 Responses 响应失败: %w", err)
		}
	}
	if originalReq != nil {
		historyOutput, err := respitems.ResponsesHistoryOutput(responsesResp.Output, responsesResp.Status == "incomplete")
		if err != nil {
			return &metricsUsage, err
		}
		if err := commitResponsesTurn(c, sessionManager, originalReq, historyOutput, sessionTokens, responsesResp.ID, responseUpstreamOwner(resp), false, false); err != nil {
			return &metricsUsage, err
		}
		if snapshot := common.ResponseSessionForRequest(c); snapshot != nil && snapshot.LastResponseID != "" && !common.RequestState(c).PreviousIDDropped {
			responsesResp.PreviousID = snapshot.LastResponseID
			responsesResp.PreviousResponseID = snapshot.LastResponseID
		}
	}
	if originalReq != nil && respitems.ResponsesItemsContainCompactionFromInput(originalReq.Input) {
		clearResponsesPreviousIDs(responsesResp)
	}
	if common.RequestState(c).PreviousIDDropped {
		// 上游请求已被切换到新边界；不能把它原样返回的旧 previous ID
		// 继续交给 Cursor，否则客户端下一轮会重新走旧服务端会话。
		clearResponsesPreviousIDs(responsesResp)
	}

	body, err := json.Marshal(responsesResp)
	if err != nil {
		return &metricsUsage, fmt.Errorf("编码 Responses 响应失败: %w", err)
	}
	return &metricsUsage, common.WriteUpstreamJSON(c, resp, http.StatusOK, body)
}

func clearResponsesPreviousIDs(resp *types.ResponsesResponse) {
	if resp == nil {
		return
	}
	resp.PreviousID = ""
	resp.PreviousResponseID = ""
	if resp.Extra != nil {
		delete(resp.Extra, "previous_id")
		delete(resp.Extra, "previous_response_id")
	}
}

func isResponsesImageGenerationRequest(bodyBytes []byte) bool {
	var payload struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return false
	}
	for _, rawTool := range payload.Tools {
		var tool struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(rawTool, &tool); err == nil && tool.Type == "image_generation" {
			return true
		}
	}
	return false
}

// parseInputToItems 解析 input 为 ResponsesItem 数组
func parseInputToItems(input interface{}) ([]types.ResponsesItem, error) {
	switch v := input.(type) {
	case json.RawMessage:
		v = bytes.TrimSpace(v)
		if len(v) == 0 {
			return nil, fmt.Errorf("Responses input 不能为空")
		}
		if v[0] == '"' {
			var text string
			if err := json.Unmarshal(v, &text); err != nil {
				return nil, err
			}
			return []types.ResponsesItem{{Type: "text", Content: text}}, nil
		}
		if v[0] != '[' {
			return nil, fmt.Errorf("Responses input 必须为字符串或数组")
		}
		var items []types.ResponsesItem
		if err := json.Unmarshal(v, &items); err != nil {
			return nil, err
		}
		for index := range items {
			if items[index].Type == "" {
				return nil, fmt.Errorf("input 第 %d 项缺少 type", index)
			}
		}
		return items, nil
	case string:
		return []types.ResponsesItem{{Type: "text", Content: v}}, nil
	case []interface{}:
		items := make([]types.ResponsesItem, 0, len(v))
		for index, item := range v {
			itemMap, ok := item.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("input 第 %d 项必须是对象", index)
			}
			parsed, err := types.ParseResponsesItem(itemMap)
			if err != nil {
				return nil, fmt.Errorf("input 第 %d 项: %w", index, err)
			}
			if parsed.Type == "" {
				return nil, fmt.Errorf("input 第 %d 项缺少 type", index)
			}
			items = append(items, parsed)
		}
		return items, nil
	default:
		return nil, fmt.Errorf("unsupported input type")
	}
}

// 入口逐条校验，只保留标题所需的少量提示词，避免为验证再构造一份完整历史。
func validateResponsesInput(input any) ([]string, error) {
	raw, ok := input.(json.RawMessage)
	if !ok {
		return nil, fmt.Errorf("Responses input 必须为字符串或数组")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("Responses input 不能为空")
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		return proxycore.NormalizePromptTexts(text), nil
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("Responses input 必须为字符串或数组")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	var prompts []string
	for index := 0; decoder.More(); index++ {
		var item types.ResponsesItem
		if err := decoder.Decode(&item); err != nil {
			return nil, fmt.Errorf("input 第 %d 项: %w", index, err)
		}
		if item.Type == "" {
			return nil, fmt.Errorf("input 第 %d 项缺少 type", index)
		}
		prompts = proxycore.AppendResponsesItemPrompts(prompts, item)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return prompts, nil
}
