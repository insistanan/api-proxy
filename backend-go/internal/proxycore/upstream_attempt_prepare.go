// 上游请求准备：身份、内容安全、视觉层与同候选请求发送。
package proxycore

import (
	"fmt"
	"log"
	"net/http"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/visionlayer"
)

// 在压缩和映射前检查所有候选共享的依赖，避免换渠道掩盖装配错误。
func (a UpstreamAttempt) validateDependencies() error {
	var missing string
	switch {
	case a.Context == nil || a.Context.Request == nil:
		missing = "Context.Request"
	case a.Upstream == nil:
		missing = "Upstream"
	case a.EnvConfig == nil:
		missing = "EnvConfig"
	case a.ConfigManager == nil:
		missing = "ConfigManager"
	case a.ChannelScheduler == nil:
		missing = "ChannelScheduler"
	case a.MetricsManager == nil:
		missing = "MetricsManager"
	case a.NextAPIKey == nil:
		missing = "NextAPIKey"
	case a.BuildRequest == nil:
		missing = "BuildRequest"
	case a.HandleSuccess == nil:
		missing = "HandleSuccess"
	default:
		return nil
	}
	return fmt.Errorf("上游请求缺少必要依赖 %s", missing)
}

func (a UpstreamAttempt) prepareAllKeys() (string, error) {
	if len(a.Upstream.GetAllBaseURLs()) == 0 || len(a.Upstream.GetEnabledAPIKeys()) == 0 || len(a.URLResults) == 0 {
		return "", fmt.Errorf("渠道没有启用的 URL 或 API 密钥")
	}
	return a.ConfigManager.ResolveUpstreamProxyURL(a.Upstream)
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
		return req, "build_request", err
	}
	// 最终上游请求必须继承入站取消和共享预算，避免构建器意外使用 Background。
	version := upstreamreq.AntigravityVersionFromContext(req.Context())
	req = req.WithContext(version.Bind(a.Context.Request.Context()))
	if compactionRequest(a.Context).Kind != "native" {
		if err := applyUpstreamInferenceModes(req, upstreamCopy); err != nil {
			return req, "build_request", err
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

// 同候选重试单独记录每次发送，但共用一份 Key 指标和渠道活动记录。
func (r *allKeysRunner) prepareAndSend(step *candidateAttempt, thinkingRepair string) (*http.Response, candidateOutcome) {
	req, stage, err := r.buildPreparedAttemptRequest(step.upstream, step.apiKey)
	if thinkingRepair != "" {
		currentAvailabilityObservation(r.Context).thinkingRepair = thinkingRepair
	}
	if err != nil {
		closeRequestBody(r.APIType, req)
		return nil, r.handlePrepareFailure(*step, stage, err)
	}
	if step.lifecycle == nil {
		lifecycle := r.startAttemptLifecycle(step.baseURL, step.apiKey)
		step.lifecycle = &lifecycle
	}
	req = AttachRequestLogID(r.Context, req)
	req = req.WithContext(r.ConfigManager.UpstreamRequestContext(req.Context(), step.upstream, step.apiKey))
	req = r.observeAvailabilityRequest(req)
	resp, err := SendRequest(req, step.upstream, r.EnvConfig, r.IsStream, r.APIType, r.proxyURL, r.RequestTimeoutOverride)
	r.observeAvailabilityResponse(resp)
	if err != nil {
		return nil, r.handleSendError(*step, err)
	}
	return resp, candidateOutcome{}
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
