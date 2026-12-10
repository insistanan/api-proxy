// Package responses 提供 Responses API 的处理器
package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/api/common"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// CompactHandler Responses API compact 端点处理器
// POST /v1/responses/compact - 压缩对话上下文，用于长期代理工作流
func CompactHandler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	sessionManager *session.SessionManager,
	channelScheduler *scheduler.ChannelScheduler,
	contentSafetyPipelines ...*pipeline.Pipeline,
) gin.HandlerFunc {
	return responsesHandler(envCfg, cfgManager, sessionManager, channelScheduler, true, contentSafetyPipelines...)
}

// buildCompactRequest 只修改本次目标模型和必要缓存字段，保留原生扩展字段。
// candidate 的 BaseURL 已由编排固定，用同一地址产生 URL 与历史归属指纹。
func buildCompactRequest(c *gin.Context, upstream *config.UpstreamConfig, apiKey string,
	bodyBytes []byte, cfgManager *config.ConfigManager, sessionManager *session.SessionManager,
	conversationID string) (*http.Request, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("解析 compact 请求失败: %w", err)}
	}
	if payload == nil {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("compact 请求必须是 JSON 对象")}
	}
	var requestedModel string
	if raw, ok := payload["model"]; ok {
		if string(raw) == "null" {
			return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("compact model 必须是字符串")}
		}
		if err := json.Unmarshal(raw, &requestedModel); err != nil {
			return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("compact model 必须是字符串: %w", err)}
		}
	}
	if upstream == nil || upstream.ServiceType != converters.ResponsesUpstreamResponses {
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("当前渠道不是原生 Responses 上游，不支持 /responses/compact")}
	}
	model := config.ResolveUpstreamModel(requestedModel, upstream)
	if strings.TrimSpace(model) == "" {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("compact 请求缺少可解析的 model")}
	}
	bodyBytes, err := sjson.SetBytes(bodyBytes, "model", model)
	if err != nil {
		return nil, fmt.Errorf("设置 compact 目标模型失败: %w", err)
	}
	if err := beginResponsesTurn(c, sessionManager, bodyBytes, conversationID); err != nil {
		return nil, err
	}
	bodyBytes, err = providers.PrepareNativeResponseHistory(c.Request.Context(), responseSessions(sessionManager), conversationID,
		bodyBytes, upstream.RequestIdentity(apiKey).Fingerprint(), common.ResponseSessionForRequest(c))
	if err != nil {
		return nil, fmt.Errorf("准备 compact 历史失败: %w", err)
	}
	if upstream.DisablePromptCacheKey {
		for _, field := range []string{"prompt_cache_key", "prompt_cache_retention"} {
			bodyBytes, err = sjson.DeleteBytes(bodyBytes, field)
			if err != nil {
				return nil, fmt.Errorf("清理 compact 缓存字段失败: %w", err)
			}
		}
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, buildCompactURL(upstream), bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, &config.ConfigError{Message: fmt.Sprintf("创建 compact 请求失败: %s", err)}
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(c.Request.Header, req.URL.Host)
	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, "responses", compatibility, identity)
	if compatibility {
		upstreamreq.SeedDisguiseSession(req.Header, conversationID, identity)
		bodyBytes = upstreamreq.ApplyDisguisedIdentity(
			req.Header,
			bodyBytes,
			identity,
			upstreamreq.BodyFormatResponses,
			false,
		)
		upstreamreq.SetReplayableBody(req, bodyBytes)
	}
	req.Header.Del("authorization")
	req.Header.Del("x-api-key")
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// finishCompactResponse 在成功回程后原子替换完整 compact output 与映射。
// 本地提交失败必须中性终止，不能重发已经成功的压缩操作。
func finishCompactResponse(c *gin.Context, resp *http.Response, requestBody []byte,
	sessionManager *session.SessionManager, channelScheduler *scheduler.ChannelScheduler,
	conversationID string) (*types.Usage, error) {
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 compact 响应失败: %w", err)
	}
	respBody = codec.DecompressGzipIfNeeded(resp, respBody)
	usage := tokenusage.ExtractJSONUsage(respBody)
	if err := c.Request.Context().Err(); err != nil {
		return usage, err
	}
	respBody, err = pipeline.RunAttachedPostResponseHooks(c.Request.Context(), common.SafetyContext(c), respBody, resp)
	if err != nil {
		return usage, err
	}
	responseID, items, err := parseCompactOutput(respBody)
	if err != nil {
		return usage, &sessionCommitError{Err: err}
	}
	if sessionManager != nil {
		if err := commitResponsesTurn(c, sessionManager, nil, items, 0, responseID, responseUpstreamOwner(resp), true, false); err != nil {
			return usage, err
		}
	}

	respBody, err = clearCompactPreviousResponseIDs(respBody)
	if err != nil {
		return usage, &sessionCommitError{Err: fmt.Errorf("清理 compact 旧会话 ID 失败: %w", err)}
	}
	session.DefaultResponseChainManager().Clear(conversationID)
	upstreamreq.ForwardResponseHeaders(resp.Header, c.Writer)
	c.Data(resp.StatusCode, "application/json", respBody)
	return usage, nil
}

func clearCompactPreviousResponseIDs(body []byte) ([]byte, error) {
	result := body
	for _, path := range []string{
		"previous_id", "previous_response_id",
		"response.previous_id", "response.previous_response_id",
	} {
		if !gjson.GetBytes(result, path).Exists() {
			continue
		}
		var err error
		result, err = sjson.DeleteBytes(result, path)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func extractCompactResponseID(body []byte) string {
	for _, path := range []string{"id", "response.id"} {
		if id := strings.TrimSpace(gjson.GetBytes(body, path).String()); id != "" {
			return id
		}
	}
	return ""
}

// parseCompactOutput 只解释压缩结果，提交交由普通/流式共用的生命周期入口。
func parseCompactOutput(responseBody []byte) (string, []types.ResponsesItem, error) {
	if !json.Valid(responseBody) {
		return "", nil, fmt.Errorf("compact 响应不是完整 JSON，保留压缩前会话")
	}
	responseID := extractCompactResponseID(responseBody)
	if responseID == "" {
		return "", nil, fmt.Errorf("compact 响应缺少新 response id，无法建立压缩后的会话边界")
	}

	output := gjson.GetBytes(responseBody, "output")
	if !output.Exists() {
		output = gjson.GetBytes(responseBody, "response.output")
	}
	if !output.Exists() || !output.IsArray() || len(output.Array()) == 0 {
		return "", nil, fmt.Errorf("compact 响应缺少非空 output，保留压缩前会话")
	}
	var rawItems []interface{}
	if err := json.Unmarshal([]byte(output.Raw), &rawItems); err != nil {
		return "", nil, fmt.Errorf("解析 compact output 失败: %w", err)
	}
	items, err := parseInputToItems(rawItems)
	if err != nil {
		return "", nil, fmt.Errorf("解析 compact session item 失败: %w", err)
	}
	if err := respitems.ValidateResponsesCompactionOutput(items); err != nil {
		return "", nil, err
	}
	return responseID, items, nil
}

// buildCompactURL 与普通 Responses 共用完整地址、# 和版本前缀规则。
func buildCompactURL(upstream *config.UpstreamConfig) string {
	return upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/responses/compact", upstream.UseFullURL)
}
