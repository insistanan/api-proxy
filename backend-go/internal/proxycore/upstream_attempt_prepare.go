// 上游请求准备：身份、内容安全、视觉层与同候选请求发送。
package proxycore

import (
	"fmt"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/visionlayer"
	"log"
	"net/http"
	"time"
)

type upstreamAttemptPreflight struct {
	proxyURL string
}

func (a UpstreamAttempt) prepareAllKeys() (upstreamAttemptPreflight, bool, error) {
	if a.Upstream == nil {
		return upstreamAttemptPreflight{}, false, nil
	}
	if len(a.Upstream.GetAllBaseURLs()) == 0 || len(a.Upstream.GetEnabledAPIKeys()) == 0 || len(a.URLResults) == 0 {
		return upstreamAttemptPreflight{}, false, fmt.Errorf("渠道没有启用的 URL 或 API 密钥")
	}
	if a.MetricsManager == nil {
		return upstreamAttemptPreflight{}, false, nil
	}
	if a.NextAPIKey == nil || a.BuildRequest == nil || a.HandleSuccess == nil {
		return upstreamAttemptPreflight{}, false, nil
	}

	proxyURL, err := a.ConfigManager.ResolveUpstreamProxyURL(a.Upstream)
	if err != nil {
		return upstreamAttemptPreflight{}, false, err
	}
	return upstreamAttemptPreflight{proxyURL: proxyURL}, true, nil
}

func (a UpstreamAttempt) buildPreparedAttemptRequest(
	upstreamCopy *config.UpstreamConfig,
	apiKey string,
) (*http.Request, string, error) {
	a.beginAvailabilityObservation(upstreamCopy, apiKey)
	if err := a.Context.Request.Context().Err(); err != nil {
		return nil, "client_cancelled", err
	}
	req, err := a.BuildRequest(a.Context, upstreamCopy, apiKey)
	if err != nil {
		closeRequestBody(a.APIType, req)
		return nil, "build_request", err
	}
	// 最终上游请求必须继承入站取消和共享预算，避免构建器意外使用 Background。
	req = req.WithContext(a.Context.Request.Context())
	if compactionRequest(a.Context).Kind != "native" {
		if err := applyUpstreamInferenceModes(req, upstreamCopy); err != nil {
			closeRequestBody(a.APIType, req)
			return nil, "build_request", err
		}
	}
	if err := applyUpstreamStreamMode(req, upstreamCopy); err != nil {
		return req, "build_request", err
	}
	if a.SkipVisionLayer {
		if err := pipeline.ResetAttachedStreamRestoration(a.Context); err != nil {
			return req, "content_safety", err
		}
		if err := pipeline.RunAttachedPreRequestHooks(req.Context(), a.Context, req, upstreamCopy.Name,
			pipeline.PayloadProtocolForServiceType(upstreamCopy.ServiceType, a.APIType)); err != nil {
			return req, "content_safety", err
		}
		if err := compressHistoryImages(a.Kind, a.APIType, req); err != nil {
			return req, "image_compress", err
		}
		return req, "", nil
	}
	prepareStage, err := prepareRequestForUpstream(
		a.Context,
		a.EnvConfig,
		a.ConfigManager,
		a.ChannelScheduler,
		a.Kind,
		upstreamCopy,
		a.LogContext.Model,
		a.LogContext.ConversationID,
		req,
		a.APIType,
	)
	if err != nil {
		return req, prepareStage, err
	}
	if err := compressHistoryImages(a.Kind, a.APIType, req); err != nil {
		return req, "image_compress", err
	}
	return req, "", nil
}

func (a UpstreamAttempt) prepareCandidateUpstream(
	baseURL string,
	capabilities upstreamCapabilityState,
) *config.UpstreamConfig {
	upstreamCopy := a.Upstream.Clone()
	*upstreamCopy = upstreamCopy.ForBaseURL(baseURL)
	// 在构建正文前固化本候选的具体身份模式，避免全局热更新使正文与发送头不一致。
	upstreamCopy.ClientIdentityMode = a.ConfigManager.ClientIdentityModeFor(a.Upstream)
	upstreamCopy.DisablePromptCacheKey = capabilities.disablePromptCacheKey
	upstreamCopy.RequireReasoningContent = capabilities.requireReasoningContent
	if upstreamCopy.ServiceType == "responses" && upstreamCopy.PersistentMode == "on" && compactionRequest(a.Context).Kind != "native" {
		// 只暂停本次候选的普通档位，避免 auto 在写入持续思考前删除整个 reasoning。
		upstreamCopy.ReasoningEffort = "inherit"
	}
	recordConversationAttempt(a.Context.Services.Conversations, a.Kind, a.Upstream, a.LogContext, a.IsStream)
	return upstreamCopy
}

func (a UpstreamAttempt) retrySameCandidateRequest(
	upstreamCopy *config.UpstreamConfig,
	apiKey string,
	proxyURL string,
	logs compatRetryLogs,
) compatibilityRetryResult {
	a.Upstream = upstreamCopy
	req, preparationStage, err := a.buildPreparedAttemptRequest(upstreamCopy, apiKey)
	if logs.component == "Rectifier" {
		currentAvailabilityObservation(a.Context).thinkingRepair = logs.operation
	}
	if err != nil {
		if preparationStage != "build_request" && req != nil && req.Body != nil {
			_ = req.Body.Close()
		}
		return compatibilityRetryResult{
			PreparationStage: preparationStage,
			Err:              err,
		}
	}

	req = AttachRequestLogID(a.Context, req)
	req = req.WithContext(a.ConfigManager.UpstreamRequestContext(req.Context(), upstreamCopy, apiKey))
	req = a.observeAvailabilityRequest(req)
	resp, err := SendRequest(req, upstreamCopy, a.EnvConfig, a.IsStream, a.APIType, proxyURL, a.Permit, a.RequestTimeoutOverride)
	a.observeAvailabilityResponse(resp)
	if err != nil {
		if cancelErr := a.Context.Request.Context().Err(); cancelErr != nil {
			return compatibilityRetryResult{PreparationStage: "send_request", Err: cancelErr}
		}
		errorType := "network"
		status := 0
		if upstreamcontrol.IsLocalError(err) {
			errorType = "local_admission"
		} else if isTransportError(err) {
			status = upstreamNetworkFailure(err).Status
		}
		a.finish(upstreamCopy.BaseURL, apiKey, BindRequestLogID(a.Context), time.Now(),
			attemptResult{status: attemptFailed, statusCode: status, errorType: errorType, errorMessage: err.Error(), retried: true})
		return compatibilityRetryResult{PreparationStage: "send_request", Err: err}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return compatibilityRetryResult{Response: resp, Succeeded: true}
	}

	body, readErr := readUpstreamErrorBody(resp)
	if readErr != nil {
		if cancelErr := a.Context.Request.Context().Err(); cancelErr != nil {
			return compatibilityRetryResult{PreparationStage: "read_body", Err: cancelErr}
		}
		a.finish(upstreamCopy.BaseURL, apiKey, BindRequestLogID(a.Context), time.Now(),
			attemptResult{status: attemptFailed, statusCode: upstreamNetworkFailure(readErr).Status, errorType: "read_body", errorMessage: readErr.Error(), retried: true})
		// 读取中断：响应不完整，按网络故障处理，不返回截断 body。
		return compatibilityRetryResult{PreparationStage: "read_body", Err: fmt.Errorf("读取重试响应体失败: %w", readErr)}
	}
	a.rememberAvailabilityFailure(resp, body)
	return compatibilityRetryResult{Response: resp, Body: body}
}

func prepareRequestForUpstream(
	c *ProxyContext,
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	kind scheduler.ChannelKind,
	upstream *config.UpstreamConfig,
	model string,
	conversationID string,
	req *http.Request,
	apiType string,
) (string, error) {
	if err := pipeline.ResetAttachedStreamRestoration(c); err != nil {
		return "content_safety", err
	}
	payloadProtocol := pipeline.PayloadProtocolForServiceType(upstream.ServiceType, apiType)
	if err := pipeline.RunAttachedPreRequestHooks(c.Request.Context(), c, req, upstream.Name, payloadProtocol); err != nil {
		return "content_safety", err
	}
	if err := visionlayer.PrepareRequest(
		c.Request,
		envCfg,
		cfgManager,
		channelScheduler,
		c.Services.Conversations,
		kind,
		upstream,
		model,
		conversationID,
		req,
	); err != nil {
		return "vision_layer", err
	}
	if err := pipeline.RunAttachedPreRequestHooks(c.Request.Context(), c, req, upstream.Name, payloadProtocol); err != nil {
		return "content_safety", err
	}
	return "", nil
}

func handleContentSafetyPreparationError(c *ProxyContext, apiType string, err error) int {
	if safetyErr := pipeline.ContentSafetyErrorFrom(err); safetyErr != nil {
		if writeErr := c.Writer.SafetyError(safetyErr, false, false); writeErr != nil {
			log.Printf("[%s-ContentSafety] 协议错误写出失败: %v", apiType, writeErr)
			c.JSON(http.StatusInternalServerError, map[string]any{"error": writeErr.Error(), "code": "CONTENT_SAFETY_RESPONSE_ERROR"})
			return http.StatusInternalServerError
		}
		return http.StatusForbidden
	}
	c.JSON(http.StatusInternalServerError, map[string]any{
		"error": err.Error(),
		"code":  "CONTENT_SAFETY_HOOK_ERROR",
	})
	return http.StatusInternalServerError
}
