// 单次候选响应：兼容准备失败的收尾与成功响应交付。
package proxycore

import (
	"errors"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
	"log"
	"net/http"
	"strings"
	"time"
)

// finishAttempt 把同一份上游尝试结果交给用量账本和运行日志。
func finishAttempt(
	c *ProxyContext,
	logCtx AttemptLogContext,
	upstream *config.UpstreamConfig,
	apiType string,
	requestID string,
	baseURL string,
	apiKey string,
	status string,
	statusCode int,
	success bool,
	start time.Time,
	errorType string,
	errorMessage string,
	retried bool,
	isStream bool,
	usage *types.Usage,
) {
	observation := currentAvailabilityObservation(c)
	if observation != nil {
		if observation.recorded {
			return
		}
		observation.recorded = true
		start = observation.startedAt
	}
	if state := requestLifecycle(c); state != nil {
		state.Status = status
		state.StatusCode = statusCode
		state.ErrorType = errorType
		state.ErrorMessage = truncateLogMessage(errorMessage, 500)
	}
	finishedAt := time.Now()
	attemptID := ""
	if c != nil && c.Request != nil {
		attemptID = logger.AttemptIDFromContext(c.Request.Context())
	}
	if attemptID == "" {
		attemptID = nextAttemptLogID("attempt")
	}
	currentCacheKeepalive(c).Result(attemptID, success, usage)
	// 账本与日志共用同一份输入口径，异常只记录一次。
	tokens := attemptTokens(attemptID, usage)
	recordAttemptUsage(c, observation, attemptID, finishedAt, usage, tokens)
	if logCtx.LogStore == nil && logCtx.RequestLogStore == nil {
		return
	}
	recordAttemptLog(c, logCtx, upstream, apiType, requestID, baseURL, apiKey, attemptID, status, statusCode,
		success, start, finishedAt, errorType, errorMessage, retried, isStream, usage, tokens)
}

// candidateAttempt 绑定已准备好的单次候选：兼容重试和响应交付共享同一记账身份。
// 重试与跨 URL 状态通过指针共享，只在当前请求内使用。
type candidateAttempt struct {
	attempt          UpstreamAttempt
	baseURL          string
	apiKey           string
	originalURLIndex int
	startedAt        time.Time
	requestLogID     string
	upstream         *config.UpstreamConfig
	lifecycle        *attemptLifecycle
	failover         *upstreamFailoverState
	retries          *candidateRetryState
}

// finishRetryPreparation 处理兼容重试准备失败，保持观测收尾与协议错误写出顺序。
func (step candidateAttempt) finishRetryPreparation(preparationErr error) {
	a := step.attempt
	c := a.Context
	apiType := a.APIType
	upstream := a.Upstream
	isStream := a.IsStream
	logCtx := a.LogContext
	requestLogID := step.requestLogID
	currentBaseURL := step.baseURL
	apiKey := step.apiKey
	attemptStart := step.startedAt
	lifecycle := step.lifecycle

	if types.IsUnsupportedProtocol(preparationErr) {
		lifecycle.finalizeNeutral()
		return
	}
	var clientErr interface{ ClientRequestError() bool }
	if errors.As(preparationErr, &clientErr) && clientErr.ClientRequestError() {
		lifecycle.finalizeNeutral()
		c.JSON(http.StatusBadRequest, map[string]any{"error": map[string]any{"message": preparationErr.Error(), "type": "invalid_request_error"}})
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", http.StatusBadRequest, false, attemptStart, "invalid_request_error", preparationErr.Error(), false, isStream, nil)
		return
	}
	if upstreamcontrol.IsLocalError(preparationErr) {
		lifecycle.finalizeNeutral()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", http.StatusServiceUnavailable, false, attemptStart, "local_admission", preparationErr.Error(), true, isStream, nil)
		return
	}
	if isClientSideError(preparationErr) {
		lifecycle.finalizeClientCancelled()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "cancelled", 0, false, attemptStart, "client_cancelled", preparationErr.Error(), false, isStream, nil)
		return
	}
	status := handleContentSafetyPreparationError(c, apiType, preparationErr)
	lifecycle.finalizeNeutral()
	attemptStatus := "failed"
	if status == http.StatusForbidden {
		attemptStatus = "blocked"
	}
	finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, attemptStatus, status, false, attemptStart, "content_safety", preparationErr.Error(), false, isStream, nil)
}

// failAddress 在交付前放弃当前地址，保留底层错误供调度判断。
func (step candidateAttempt) failAddress(err error) candidateOutcome {
	step.failover.lastError = err
	step.failover.lastFailoverError = upstreamNetworkFailure(err)
	step.recordAddressFailure()
	return candidateBreakURL()
}

func (step candidateAttempt) recordAddressFailure() {
	step.lifecycle.finalizeTransportFailure()
	if step.attempt.MarkURLFailure != nil {
		step.attempt.MarkURLFailure(step.baseURL)
	}
}

// deliverResponse 完成本候选收尾，并区分切换地址、重选 Key 和停止交付。
func (step candidateAttempt) deliverResponse(resp *http.Response) candidateOutcome {
	a := step.attempt
	c := a.Context
	channelScheduler := a.ChannelScheduler
	apiType := a.APIType
	upstream := a.Upstream
	isStream := a.IsStream
	logCtx := a.LogContext
	requestLogID := step.requestLogID
	currentBaseURL := step.baseURL
	originalIdx := step.originalURLIndex
	apiKey := step.apiKey
	attemptStart := step.startedAt
	upstreamCopy := step.upstream
	lifecycle := step.lifecycle

	var usage *types.Usage
	startedDelivery := time.Now()
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	sse := strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
	err := adaptUpstreamStreamMode(c.Request.Context(), resp, upstreamCopy, isStream, int64(a.EnvConfig.Current().MaxRequestBodySize))
	if err == nil {
		usage, err = a.HandleSuccess(c, resp, upstreamCopy, apiKey)
	}
	deliveredAt := time.Now()
	if sse {
		log.Printf("[%s-SSE] attemptId=%s 流处理耗时=%s 成功=%t", apiType, logger.AttemptIDFromContext(c.Request.Context()),
			deliveredAt.Sub(startedDelivery).Round(time.Millisecond), err == nil)
	}
	if streamFailure, ok := providers.IsUpstreamStreamFailed(err); ok {
		if observation := currentAvailabilityObservation(c); observation != nil {
			observation.evidence = streamFailure.Payload
		}
	}
	// 回调结束即交还响应所有权；失败重试前也必须释放共享名额。
	_ = resp.Body.Close()
	// HandleSuccess 成功返回代表协议响应已交付。客户端随后结束 SSE 或
	// 关闭连接，不应覆盖本轮成功；交付前的取消仍由响应处理器返回错误。
	if cancelErr := c.Request.Context().Err(); err != nil && cancelErr != nil {
		lifecycle.finalizeClientCancelled()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "cancelled", resp.StatusCode, false, attemptStart, "client_cancelled", cancelErr.Error(), false, isStream, usage)
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, usage, cancelErr).withHealth(channelHealthNeutral))
	}
	if err != nil {
		return step.deliveredResponseFailure(resp, err, usage)
	}

	if a.MarkURLSuccess != nil {
		a.MarkURLSuccess(currentBaseURL)
	}

	lifecycle.finalizeSuccessful(usage)
	finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "completed", resp.StatusCode, true, attemptStart, "", "", false, isStream, usage)
	// 记录会话 BaseURL 粘滞，后续请求优先同 URL 以利 prompt cache
	if channelScheduler != nil && logCtx.ConversationID != "" {
		channelScheduler.SetPreferredBaseURL(logCtx.ConversationID, currentBaseURL)
		// 这里仍持有实际交付候选，外层可能只知道映射前的渠道。
		if registry := c.Services.Conversations; registry != nil {
			registry.MarkSuccess(logCtx.ConversationID, conversation.DeliveryTarget{
				Kind: string(a.Kind), ChannelID: upstreamCopy.ID, ChannelIndex: logCtx.ChannelIndex,
				ChannelName: upstreamCopy.Name, Model: config.ResolveUpstreamModel(a.RequestedModel, upstreamCopy),
				DeliveredAt: deliveredAt,
			})
		}
	}
	return candidateDone(newUpstreamAttemptResult(true, apiKey, originalIdx, nil, usage, nil).withHealth(channelHealthSuccess))
}

// deliveredResponseFailure 处理响应交付阶段的失败，并给出候选去留。
func (step candidateAttempt) deliveredResponseFailure(resp *http.Response, err error, usage *types.Usage) candidateOutcome {
	a := step.attempt
	c := a.Context
	cfgManager := a.ConfigManager
	apiType := a.APIType
	upstream := a.Upstream
	isStream := a.IsStream
	logCtx := a.LogContext
	requestLogID := step.requestLogID
	currentBaseURL := step.baseURL
	apiKey := step.apiKey
	attemptStart := step.startedAt
	upstreamCopy := step.upstream
	lifecycle := step.lifecycle
	failoverState := step.failover
	retryState := step.retries

	failoverState.lastError = err
	decision := classifyResponseProcessingError(err, c.Writer.Written())
	// 本渠道最终健康结果：除"响应已提交后的真实上游中断"按失败
	// 记账外，取消/内容安全/本地检查错误均为中性。
	health := channelHealthNeutral
	switch decision.action {
	case responseProcessingLocalFailure:
		lifecycle.finalizeNeutral()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", http.StatusInternalServerError, false, attemptStart, "local_response", err.Error(), false, isStream, usage)
		if !c.Writer.Written() {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": map[string]any{"message": err.Error(), "type": "local_response_error"}})
		}
	case responseProcessingClientCancelled:
		// 客户端取消/断开：计入总请求数但不计入失败
		lifecycle.finalizeClientCancelled()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "cancelled", resp.StatusCode, false, attemptStart, "client_cancelled", err.Error(), false, isStream, usage)
		log.Printf("[%s-Cancel] 请求已取消，停止渠道 failover", apiType)

	case responseProcessingContentSafety:
		lifecycle.finalizeNeutral()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "blocked", http.StatusForbidden, false, attemptStart, "content_safety", decision.safetyErr.Error(), false, isStream, usage)
		if c.Writer.Written() {
			if writeErr := c.Writer.SafetyError(decision.safetyErr, true, false); writeErr != nil {
				log.Printf("[%s-ContentSafety] 流错误写出失败: %v", apiType, writeErr)
			}
		} else {
			if writeErr := c.Writer.SafetyError(decision.safetyErr, false, false); writeErr != nil {
				log.Printf("[%s-ContentSafety] 协议错误写出失败: %v", apiType, writeErr)
				c.JSON(http.StatusInternalServerError, map[string]any{"error": writeErr.Error(), "code": "CONTENT_SAFETY_RESPONSE_ERROR"})
			}
		}

	case responseProcessingContentSafetyHook:
		lifecycle.finalizeNeutral()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", http.StatusInternalServerError, false, attemptStart, "content_safety_hook", decision.hookErr.Error(), false, isStream, usage)
		log.Printf("[%s-ContentSafety] 本地响应检查失败: %v", apiType, decision.hookErr)
		if c.Writer.Written() {
			if writeErr := c.Writer.SafetyError(decision.hookErr, true, true); writeErr != nil {
				log.Printf("[%s-ContentSafety] 流内部错误写出失败: %v", apiType, writeErr)
			}
		} else {
			c.JSON(http.StatusInternalServerError, map[string]any{
				"error": "内容安全检查失败",
				"code":  "CONTENT_SAFETY_HOOK_ERROR",
			})
		}

	case responseProcessingRetryCandidate:
		lifecycle.finalizeNeutral()
		// 容量类错误（上游未产出内容）：中性结束候选。
		failoverState.markNeutralTermination()

		candidate := currentBaseURL + "\x00" + apiKey
		canRetry := retryState.CanRetryCandidate(candidate, c.Request.Context())
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", resp.StatusCode, false, attemptStart, availability.ModelCapacity, err.Error(), canRetry, isStream, usage)
		if canRetry {
			retryCount := retryState.RecordCandidateRetry(candidate)
			log.Printf("[%s-Capacity] 上游未产出内容，使用同一 BaseURL 和 Key 重试 (%d/%d)", apiType, retryCount, defaultMaxSameCandidateRetries)
			return candidateRetry()
		}

		// 仅在本次请求内排除该 Key，继续其他候选；不写入 Key 熔断和失败率。
		retryState.MarkKeyFailed(apiKey)
		failoverState.lastFailoverError = &FailoverError{Status: http.StatusServiceUnavailable, Body: []byte(err.Error())}
		return candidateRetry()

	case responseProcessingChannelFailure:
		// 真实渠道故障：计入失败指标
		failureStatus := resp.StatusCode
		if failureStatus >= http.StatusOK && failureStatus < http.StatusMultipleChoices {
			failureStatus = http.StatusBadGateway
		}
		shouldRetryResponseProcessing := !c.Writer.Written()
		if isTransportError(err) {
			failureStatus = upstreamNetworkFailure(err).Status
			finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", failureStatus, false, attemptStart, "network", err.Error(), shouldRetryResponseProcessing, isStream, usage)
			log.Printf("[%s-BaseURL] 上游响应读取中断 attemptId=%s: %s", apiType, logger.AttemptIDFromContext(c.Request.Context()), truncateLogMessage(err.Error(), utils.ErrorPayloadLimit))
			if shouldRetryResponseProcessing {
				return step.failAddress(err)
			}
			step.recordAddressFailure()
			return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, usage, err).withHealth(channelHealthFailure))
		}
		cfgManager.MarkKeyAsFailed(upstreamCopy, apiKey, apiType)
		lifecycle.finalizeFailed()
		finishAttempt(c, logCtx, upstream, apiType, requestLogID, currentBaseURL, apiKey, "failed", failureStatus, false, attemptStart, "response_processing", err.Error(), shouldRetryResponseProcessing, isStream, usage)
		log.Printf("[%s-Key] 警告: 响应处理失败: %s", apiType, truncateLogMessage(err.Error(), utils.ErrorPayloadLimit))
		if shouldRetryResponseProcessing {
			retryState.MarkKeyFailed(apiKey)
			endpointFailure := true
			if streamFailure, ok := providers.IsUpstreamStreamFailed(err); ok {
				// 流内错误沿用结构化分类，凭据或模型拒绝同样不能降序整个地址。
				endpointFailure = !streamFailure.Capacity && upstreamreq.IsEndpointFailure(failureStatus, []byte(streamFailure.Payload))
			}
			if a.MarkURLFailure != nil && endpointFailure {
				a.MarkURLFailure(currentBaseURL)
			}
			failoverState.lastFailoverError = &FailoverError{
				Status: failureStatus,
				Body:   []byte(err.Error()),
			}
			return candidateRetry()
		}
		// 响应已提交后的真实上游中断：渠道按失败记账，但不再故障转移。
		health = channelHealthFailure
	}
	return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, usage, err).withHealth(health))
}
