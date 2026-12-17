package proxycore

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/visionlayer"
)

// handlePrepareFailure 处理候选请求准备阶段的失败。
func (r *allKeysRunner) handlePrepareFailure(step candidateAttempt, prepareStage string, err error) candidateOutcome {
	if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil || isClientSideError(err) {
		if cancelErr != nil {
			err = cancelErr
		}
		if step.lifecycle != nil {
			return step.cancelResponse(0, err)
		}
		step.finish(attemptResult{status: attemptCancelled, errorType: "client_cancelled", errorMessage: err.Error()})
		return candidateDone(handledNeutral(err))
	}
	// 首次构建时尚未登记活动，兼容重试则需要结束已启动的候选。
	if step.lifecycle != nil {
		step.lifecycle.finalizeNeutral()
	}
	if upstreamcontrol.IsLocalError(err) {
		return step.localFailure(err)
	}
	if prepareStage == "build_request" {
		return r.handleBuildRequestFailure(step, err)
	}

	if prepareStage == "content_safety" {
		status := handleContentSafetyPreparationError(r.Context, r.APIType, err)
		statusResult := attemptFailed
		if status == http.StatusForbidden {
			statusResult = attemptBlocked
		}
		step.finish(attemptResult{status: statusResult, statusCode: status, errorType: prepareStage, errorMessage: err.Error()})
		// 内容安全准备失败：本地检查系统问题，中性结束。
		return candidateDone(handledNeutral(err))
	}

	if prepareStage == "image_compress" {
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusInternalServerError, errorType: prepareStage, errorMessage: err.Error()})
		r.Context.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error(), "code": "IMAGE_COMPRESS_ERROR"})
		// 本地改写失败与渠道无关，中性结束。
		return candidateDone(handledNeutral(err))
	}

	status, code := visionlayer.ErrorResponse(err)
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	step.finish(attemptResult{status: attemptFailed, statusCode: status, errorType: "vision_layer", errorMessage: err.Error(), retried: true})
	if r.ConfigManager.GetFuzzyModeEnabledForProtocol(string(r.Kind)) && r.ChannelScheduler.GetActiveChannelCountForModel(r.Kind, r.LogContext.Model) > 1 {
		body := codec.MustMarshal(payload)
		// 视觉层本地失败：中性结束，交给外层换渠道。
		return candidateDone(UpstreamAttemptResult{
			FailoverError: &FailoverError{Status: status, Body: body},
			LastError:     err,
			Health:        channelHealthNeutral,
		})
	}
	r.Context.JSON(status, payload)
	return candidateDone(handledNeutral(err))
}

func (r *allKeysRunner) handleBuildRequestFailure(step candidateAttempt, err error) candidateOutcome {
	if types.IsUnsupportedProtocol(err) {
		body := codec.MustMarshal(map[string]any{"error": map[string]any{"message": err.Error(), "type": "unsupported_protocol", "code": "unsupported_protocol"}})
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusBadRequest, errorType: "unsupported_protocol", errorMessage: err.Error(), retried: true})
		// 更换 Key 或 URL 不能补齐协议能力；交给模型层的其他目标渠道。
		return candidateDone(UpstreamAttemptResult{
			FailoverError: &FailoverError{Status: http.StatusBadRequest, Body: body},
			LastError:     err,
			Health:        channelHealthNeutral,
		})
	}

	var requestErr *RequestValidationError
	var configErr *config.ConfigError
	var optionsErr *conversion.OptionsError
	var clientErr interface{ ClientRequestError() bool }
	if errors.As(err, &requestErr) || errors.As(err, &configErr) || errors.As(err, &optionsErr) || (errors.As(err, &clientErr) && clientErr.ClientRequestError()) {
		status, errorType := http.StatusBadRequest, "invalid_request_error"
		if configErr != nil || optionsErr != nil {
			status, errorType = http.StatusInternalServerError, "configuration_error"
		}
		step.finish(attemptResult{status: attemptFailed, statusCode: status, errorType: errorType, errorMessage: err.Error()})
		r.Context.JSON(status, map[string]any{"error": map[string]any{"message": err.Error(), "type": errorType, "code": errorType}})
		return candidateDone(handledNeutral(err))
	}

	// 上游已拒绝原请求。兼容重建失败时保留本地错误，不能拿原拒绝继续轮换 Key。
	if step.lifecycle != nil {
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusInternalServerError, errorType: "build_request", errorMessage: err.Error()})
		return candidateDone(UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral})
	}
	// 仅构建失败时返回本地错误。其他候选已经发出时，保留实际的上游结果。
	r.failover.preparationErr = err
	step.retries.MarkKeyFailed(step.apiKey)
	step.finish(attemptResult{status: attemptFailed, errorType: "build_request", errorMessage: err.Error(), retried: true})
	return candidateRetry()
}

func (r *allKeysRunner) handleSendError(step candidateAttempt, err error) candidateOutcome {
	if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
		return step.cancelResponse(0, cancelErr)
	}
	if localKind := localSendFailureKind(err); localKind != "" {
		step.lifecycle.finalizeNeutral()
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusInternalServerError, errorType: localKind, errorMessage: err.Error()})
		return candidateDone(UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral})
	}
	if upstreamcontrol.IsLocalError(err) {
		step.lifecycle.finalizeNeutral()
		return step.localFailure(err)
	}

	r.failover.lastError = err
	// 区分客户端取消和真实渠道故障（统一口径）
	if isClientSideError(err) {
		// 客户端取消：不计入失败，不触发 failover
		step.lifecycle.finalizeClientCancelled()
		step.finish(attemptResult{status: attemptCancelled, errorType: "client_cancelled", errorMessage: err.Error()})
		log.Printf("[%s-Cancel] 请求已取消（SendRequest 阶段）", r.APIType)
		// 客户端明确取消：中性结束，立即停止。
		return candidateDone(handledNeutral(err))
	}

	if isTransportError(err) {
		// BaseURL/网络传输层错误（DNS、连接拒绝、TLS 握手、超时等）：
		// 换同 URL 下的其他 Key 无法恢复，直接跳过该 BaseURL 剩余 Key，且不污染单个 Key 指标。
		step.recordAddressFailure()
		r.failover.lastFailoverError = upstreamNetworkFailure(err)
		step.finish(attemptResult{status: attemptFailed, statusCode: r.failover.lastFailoverError.Status, errorType: "network", errorMessage: err.Error(), retried: true})
		log.Printf("[%s-BaseURL] 警告: 传输层错误，跳过当前 BaseURL 剩余 Key: %v", r.APIType, err)
		return candidateBreakURL()
	}

	// 真实渠道故障：计入失败，继续 failover
	step.retries.MarkKeyFailed(step.apiKey)
	r.ConfigManager.MarkKeyAsFailed(step.upstream, step.apiKey, r.APIType)
	step.lifecycle.finalizeFailed()
	if r.MarkURLFailure != nil {
		r.MarkURLFailure(step.baseURL)
	}
	step.finish(attemptResult{status: attemptFailed, errorType: "network", errorMessage: err.Error(), retried: true})
	log.Printf("[%s-Key] 警告: API密钥失败: %v", r.APIType, err)
	return candidateRetry()
}

func (step candidateAttempt) localFailure(err error) candidateOutcome {
	step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusServiceUnavailable, errorType: "local_admission", errorMessage: err.Error(), retried: true})
	if skipLocalAdmissionCandidate(err, step.failover, step.retries, step.apiKey) {
		return candidateRetry()
	}
	return candidateDone(localAdmissionResult(step.attempt.Context, err, false))
}

func (step candidateAttempt) cancelResponse(status int, err error) candidateOutcome {
	step.lifecycle.finalizeClientCancelled()
	step.finish(attemptResult{status: attemptCancelled, statusCode: status, errorType: "client_cancelled", errorMessage: err.Error()})
	return candidateDone(handledNeutral(err))
}

// handleErrorResponse 处理非 2xx 响应。
// candidateContinue 时返回可交付的响应，可能来自兼容重试。
func (r *allKeysRunner) handleErrorResponse(step candidateAttempt, resp *http.Response) (*http.Response, candidateOutcome) {
	currentBaseURL := step.baseURL
	apiKey := step.apiKey

	respBodyBytes, readErr := readUpstreamErrorBody(resp)
	if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
		return nil, step.cancelResponse(resp.StatusCode, cancelErr)
	}
	if readErr != nil {
		// 非 2xx 已明确拒绝请求，保留请求内轮换，但不冷却 Key 或交付截断正文。
		r.failover.lastError = fmt.Errorf("读取上游错误响应体失败: %w", readErr)
		r.failover.lastFailoverError = upstreamNetworkFailure(readErr)
		step.retries.MarkKeyFailed(apiKey)
		step.recordAddressFailure()
		step.finish(attemptResult{status: attemptFailed, statusCode: r.failover.lastFailoverError.Status, errorType: "read_body", errorMessage: readErr.Error(), retried: true})
		log.Printf("[%s-BaseURL] 警告: 读取上游错误响应体失败 (状态: %d): %v", r.APIType, resp.StatusCode, readErr)
		return nil, candidateRetry()
	}
	if outcome := r.handleRejection(step, resp, respBodyBytes); outcome.action != candidateContinue {
		return nil, outcome
	}

	resp, respBodyBytes, outcome := r.retryCompatibility(step, resp, respBodyBytes)
	if outcome.action != candidateContinue {
		return nil, outcome
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		decision := r.decideUpstreamFailure(resp.StatusCode, respBodyBytes)
		switch decision.action {
		case upstreamFailureTryNextChannel:
			// 内容审核与当前请求正文、上游策略相关。不要换 Key，也不要计入渠道故障；
			// 多渠道可用时把原始错误交给外层继续选渠。
			step.lifecycle.finalizeNeutral()

			r.failover.lastError = fmt.Errorf("上游内容审核拒绝请求")
			r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: respBodyBytes}
			step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: decision.errorType, errorMessage: string(respBodyBytes), retried: true})
			log.Printf("[%s-ContentPolicy] 渠道 %s 拒绝请求，跳过当前渠道", r.APIType, r.Upstream.Name)
			// 内容审核拒绝：中性结束；重试决定由外层按协议的审核转移规则处理。
			return nil, candidateDone(UpstreamAttemptResult{FailoverError: r.failover.lastFailoverError, LastError: r.failover.lastError, Health: channelHealthNeutral})

		case upstreamFailureTryNextKey:
			r.failover.lastError = fmt.Errorf("上游错误: %d", resp.StatusCode)
			step.retries.MarkKeyFailed(apiKey)
			r.ConfigManager.MarkKeyAsFailed(step.upstream, apiKey, r.APIType)
			step.lifecycle.finalizeFailed()
			if r.MarkURLFailure != nil && !decision.quotaRelated && upstreamreq.IsEndpointFailure(resp.StatusCode, respBodyBytes) {
				r.MarkURLFailure(currentBaseURL)
			}
			log.Printf("[%s-Key] 警告: API密钥失败 (状态: %d)，尝试下一个密钥", r.APIType, resp.StatusCode)

			r.failover.lastFailoverError = &FailoverError{
				Status: resp.StatusCode,
				Body:   respBodyBytes,
			}

			if decision.quotaRelated {
				r.failover.deprioritizeCandidates[apiKey] = true
			}
			step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: decision.errorType, errorMessage: string(respBodyBytes), retried: true})
			return nil, candidateRetry()

		case upstreamFailureRespond:
			// 非 failover 错误，记录失败指标后返回（请求已处理）。
			// 注意：lifecycle 记的是 Key 级指标；渠道级健康结果为中性
			// （请求参数/尺寸等错误与渠道健康无关）。
			step.lifecycle.finalizeFailed()
			step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: decision.errorType, errorMessage: string(respBodyBytes)})
			restoredBody, restoreErr := pipeline.RestoreAttachedResponseBody(r.Context, respBodyBytes)
			if restoreErr != nil {
				r.Context.JSON(http.StatusInternalServerError, map[string]any{"error": "敏感信息还原失败", "code": "CONTENT_SAFETY_HOOK_ERROR"})
				return nil, candidateDone(handledNeutral(restoreErr))
			}
			r.Context.Data(resp.StatusCode, "application/json", restoredBody)
			return nil, candidateDone(handledNeutral(nil))
		}
	}
	return resp, candidateOutcome{}
}

// 首次发送和兼容重试都按本次完整的拒绝响应决定是否消耗同一份容量重试额度。
func (r *allKeysRunner) handleRejection(step candidateAttempt, resp *http.Response, body []byte) candidateOutcome {
	r.rememberAvailabilityFailure(resp, body)
	if resp.StatusCode == http.StatusTooManyRequests {
		return r.handleRateLimited(step, resp, body)
	}
	return r.handleModelCapacity(step, resp, body)
}

// handleModelCapacity 识别“模型暂时满载”并按中性结束处理。
func (r *allKeysRunner) handleModelCapacity(step candidateAttempt, resp *http.Response, body []byte) candidateOutcome {
	if !IsUpstreamModelCapacityError(body) {
		return candidateOutcome{}
	}
	step.lifecycle.finalizeNeutral()

	r.failover.lastError = fmt.Errorf("上游模型暂时满载")
	r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: body}
	// 模型容量状态：即使后续重试耗尽，渠道结束原因也是中性。
	r.failover.markNeutralTermination()
	candidate := step.baseURL + "\x00" + step.apiKey
	canRetry := step.retries.CanRetryCandidate(candidate, r.Context.Request.Context())
	step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: availability.ModelCapacity, errorMessage: string(body), retried: canRetry})
	if canRetry {
		retryCount := step.retries.RecordCandidateRetry(candidate)
		log.Printf("[%s-Capacity] 模型暂时满载，使用同一 BaseURL 和 Key 重试 (%d/%d)", r.APIType, retryCount, defaultMaxSameCandidateRetries)
		return candidateRetry()
	}
	step.retries.MarkKeyFailed(step.apiKey)
	return candidateRetry()
}

// handleRateLimited 在完整读取拒绝响应后决定是否重建。冷却只由发送出口登记。
func (r *allKeysRunner) handleRateLimited(step candidateAttempt, resp *http.Response, body []byte) candidateOutcome {
	ctx := r.Context.Request.Context()
	r.Context.State.sawRateLimit = true
	cooldown := r.ConfigManager.RetryCooldown(ctx, step.upstream, step.apiKey)
	if cooldown.Removed && cooldown.Until.IsZero() {
		// 读体期间配置移除了组合，保留响应头到达时的截止时间。
		cooldown.Until = currentAvailabilityObservation(r.Context).retryAfterUntil
		cooldown.Source = "removed"
	}
	failure := &FailoverError{Status: resp.StatusCode, Body: body, retryAt: cooldown.Until}
	candidate := step.baseURL + "\x00" + step.apiKey
	kind := upstreamreq.ClassifyResponseError(body)
	errorType, decision := "rate_limit", "retry"
	switch kind {
	case upstreamreq.ErrorRequestRejected:
		errorType, decision = "invalid_request_error", "request_rejected"
	case upstreamreq.ErrorCredential:
		errorType, decision = "credential_or_quota", "credential_or_quota"
	case upstreamreq.ErrorModelUnsupported:
		errorType, decision = "model_unavailable", "model_unsupported"
	default:
		if IsUpstreamModelCapacityError(body) {
			errorType = availability.ModelCapacity
		}
		if cooldown.Removed {
			decision = "candidate_removed"
		} else if cooldown.ExceedsBudget {
			decision = "cooldown_exceeds_budget"
		} else if !step.retries.CanRetryCandidate(candidate, ctx) {
			decision = "retry_exhausted"
		}
	}
	if err := ctx.Err(); err != nil {
		return step.cancelResponse(resp.StatusCode, err)
	}
	message := fmt.Sprintf("上游 429，分类=%s，冷却来源=%s，剩余=%ss，连续限流=%d，决策=%s",
		errorType, cooldown.Source, failure.RetryAfter(), cooldown.Streak, decision)
	log.Printf("[%s-RateLimit] requestId=%s %s", r.APIType, step.requestLogID, message)
	step.lifecycle.finalizeNeutral()
	step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: errorType, errorMessage: message, retried: decision == "retry"})
	if kind == upstreamreq.ErrorRequestRejected {
		// 终止所有轮换，由入口按客户端协议和故障转移设置交付。
		return candidateDone(UpstreamAttemptResult{
			FailoverError: failure, LastError: errors.New(message), Health: channelHealthNeutral, AbortFailover: true,
		})
	}
	r.failover.lastError = errors.New(message)
	r.failover.lastFailoverError = failure
	if decision == "retry" {
		step.retries.RecordCandidateRetry(candidate)
	} else {
		r.failover.markNeutralTermination()
		step.retries.MarkKeyFailed(step.apiKey)
	}
	return candidateRetry()
}

// deliverSuccess 处理已确认可交付的响应：quota 降级、2xx 错误信封嗅探和交付。
func (r *allKeysRunner) deliverSuccess(step candidateAttempt, resp *http.Response) candidateOutcome {
	// 成功响应：处理 quota key 降级
	if r.DeprioritizeKey != nil {
		for key := range r.failover.deprioritizeCandidates {
			r.DeprioritizeKey(key)
		}
	}

	// 2xx 错误信封检测：部分 OpenAI 兼容网关用 HTTP 200 包错误 body 返回。
	// 非流式 JSON 响应先缓冲校验，命中错误信封按 Key 失败处理继续 failover。
	// 流式响应直接交给 HandleSuccess（防御在 streams 层 prime-then-commit）。
	// 超过读取上限的响应按读失败处理。
	if !r.IsStream && looksLikeJSONResponse(resp) {
		var sniff []byte
		var readErr error
		sniffComplete := true
		if r.Kind == scheduler.ChannelKindImages {
			sniff, sniffComplete, readErr = readImagesErrorEnvelopePrefix(resp)
		} else {
			sniff, readErr = readBodyWithLimit(resp.Body, resp.ContentLength, maxEnvelopeSniffBytes)
		}
		if readErr != nil {
			// 响应体读取中断/超上限：连接已不可靠或响应异常巨大，按网络故障处理。
			// body 不会被 HandleSuccess 接手，必须显式关闭，否则连接不归还连接池。
			r.closeBody(resp)
			if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
				return step.cancelResponse(resp.StatusCode, cancelErr)
			}
			step.finish(attemptResult{status: attemptFailed, statusCode: upstreamNetworkFailure(readErr).Status, errorType: "read_body", errorMessage: readErr.Error(), retried: true})
			log.Printf("[%s-BaseURL] 警告: 读取上游响应体失败 (状态: %d): %v", r.APIType, resp.StatusCode, readErr)
			return step.failAddress(readErr)
		}
		if sniffComplete && upstreamreq.IsUpstreamErrorEnvelope(sniff) {
			r.closeBody(resp)
			r.failover.lastError = fmt.Errorf("上游 2xx 响应携带错误信封")
			r.failover.lastFailoverError = &FailoverError{Status: http.StatusBadGateway, Body: sniff}
			step.retries.MarkKeyFailed(step.apiKey)
			r.ConfigManager.MarkKeyAsFailed(step.upstream, step.apiKey, r.APIType)
			step.lifecycle.finalizeFailed()
			if r.MarkURLFailure != nil && upstreamreq.IsEndpointFailure(resp.StatusCode, sniff) {
				r.MarkURLFailure(step.baseURL)
			}
			step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusBadGateway, errorType: "error_envelope", errorMessage: string(sniff), retried: true})
			log.Printf("[%s-Envelope] 渠道 %s 返回 2xx 错误信封，尝试下一个密钥", r.APIType, r.Upstream.Name)
			return candidateRetry()
		}
		// 非命中：用不可变包装放回，HandleSuccess 可通过 BodyImmutableBytes 零拷贝读取。
		if sniffComplete {
			r.closeBody(resp)
			resp.Body = upstreamreq.NewImmutableBody(sniff)
		}
	}

	return step.deliverResponse(resp)
}
