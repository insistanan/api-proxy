// 候选尝试的结果归类、协议兼容重试与失败处理。
// 本文件把准备/发送/响应错误映射为候选动作（换 Key、换 URL、结束），
// 并实现同候选的能力探测、思考整流、审核转义与图片降级重试。

package proxycore

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"insistanan/api-proxy/internal/dialogue/prompt/rectifier"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/mediasanitizer"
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
		r.Context.WriteError(http.StatusInternalServerError, "IMAGE_COMPRESS_ERROR", err.Error())
		// 本地改写失败与渠道无关，中性结束。
		return candidateDone(handledNeutral(err))
	}

	status, code := visionlayer.ErrorResponse(err)
	step.finish(attemptResult{status: attemptFailed, statusCode: status, errorType: "vision_layer", errorMessage: err.Error(), retried: true})
	if r.ConfigManager.GetFuzzyModeEnabledForProtocol(string(r.Kind)) && r.ChannelScheduler.GetActiveChannelCountForModel(r.Kind, r.LogContext.Model) > 1 {
		body := codec.MustMarshal(ProxyErrorBody(r.Kind, status, code, err.Error()))
		// 视觉层本地失败：中性结束，交给外层换渠道。
		return candidateDone(UpstreamAttemptResult{
			FailoverError: &FailoverError{Status: status, Body: body},
			LastError:     err,
			Health:        channelHealthNeutral,
		})
	}
	r.Context.WriteError(status, code, err.Error())
	return candidateDone(handledNeutral(err))
}

func (r *allKeysRunner) handleBuildRequestFailure(step candidateAttempt, err error) candidateOutcome {
	if types.IsUnsupportedProtocol(err) {
		body := codec.MustMarshal(ProxyErrorBody(r.Kind, http.StatusBadRequest, "UNSUPPORTED_PROTOCOL", err.Error()))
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
		r.Context.WriteError(status, errorType, err.Error())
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

	if errors.Is(err, errExtendedHeaderTimeout) {
		// 上游可能已开始计费，不能通过其他 Key、地址、映射或渠道再次执行。
		step.lifecycle.finalizeNeutral()
		failure := &FailoverError{Status: http.StatusGatewayTimeout, Body: []byte(errExtendedHeaderTimeout.Error())}
		step.finish(attemptResult{status: attemptFailed, statusCode: failure.Status, errorType: httpclient.SendErrorType(err), errorMessage: err.Error()})
		return candidateDone(UpstreamAttemptResult{
			FailoverError: failure, LastError: err, Health: channelHealthNeutral, AbortFailover: true,
		})
	}
	if isTransportError(err) {
		// BaseURL/网络传输层错误（DNS、连接拒绝、TLS 握手、超时等）：
		// 换同 URL 下的其他 Key 无法恢复，直接跳过该 BaseURL 剩余 Key，且不污染单个 Key 指标。
		step.recordAddressFailure()
		r.failover.lastFailoverError = upstreamNetworkFailure(err)
		step.finish(attemptResult{status: attemptFailed, statusCode: r.failover.lastFailoverError.Status, errorType: httpclient.SendErrorType(err), errorMessage: err.Error(), retried: true})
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
	step.finish(attemptResult{status: attemptFailed, errorType: httpclient.SendErrorType(err), errorMessage: err.Error(), retried: true})
	log.Printf("[%s-Key] 警告: API密钥失败: %v", r.APIType, err)
	return candidateRetry()
}

func (step candidateAttempt) localFailure(err error) candidateOutcome {
	step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusServiceUnavailable, errorType: httpclient.SendErrorType(err), errorMessage: err.Error(), retried: true})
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

	rejection, readErr := readUpstreamErrorBody(resp)
	if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
		return nil, step.cancelResponse(resp.StatusCode, cancelErr)
	}
	if readErr != nil {
		// 非 2xx 已明确拒绝请求，保留请求内轮换，但不冷却 Key 或交付截断正文。
		r.failover.lastError = fmt.Errorf("读取上游错误响应体失败: %w", readErr)
		r.failover.lastFailoverError = upstreamNetworkFailure(readErr)
		step.retries.MarkKeyFailed(apiKey)
		step.recordAddressFailure()
		step.finish(attemptResult{status: attemptFailed, statusCode: r.failover.lastFailoverError.Status, errorType: httpclient.BodyErrorType(readErr, "read_body"), errorMessage: readErr.Error(), retried: true})
		log.Printf("[%s-BaseURL] 警告: 读取上游错误响应体失败 (状态: %d): %v", r.APIType, resp.StatusCode, readErr)
		return nil, candidateRetry()
	}
	if outcome := r.handleRejection(step, resp, rejection); outcome.action != candidateContinue {
		return nil, outcome
	}

	resp, rejection, outcome := r.retryCompatibility(step, resp, rejection)
	if outcome.action != candidateContinue {
		return nil, outcome
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBodyBytes := rejection.body
		decision := r.decideUpstreamFailure(resp.StatusCode, rejection)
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
			if r.MarkURLFailure != nil && !decision.quotaRelated && rejection.failure.EndpointFailure {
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
				r.Context.WriteError(http.StatusInternalServerError, "CONTENT_SAFETY_HOOK_ERROR", "敏感信息还原失败")
				return nil, candidateDone(handledNeutral(restoreErr))
			}
			r.Context.Data(resp.StatusCode, "application/json", restoredBody)
			return nil, candidateDone(handledNeutral(nil))
		}
	}
	return resp, candidateOutcome{}
}

// 首次发送和兼容重试都按本次完整的拒绝响应决定是否消耗同一份容量重试额度。
func (r *allKeysRunner) handleRejection(step candidateAttempt, resp *http.Response, rejection upstreamRejection) candidateOutcome {
	r.rememberAvailabilityFailure(resp, rejection)
	if resp.StatusCode == http.StatusTooManyRequests {
		return r.handleRateLimited(step, resp, rejection)
	}
	if rejection.failure.ModelCapacity {
		return r.handleModelCapacity(step, resp, rejection.body)
	}
	return candidateOutcome{}
}

// handleModelCapacity 对已确认的模型满载按中性结束处理。
func (r *allKeysRunner) handleModelCapacity(step candidateAttempt, resp *http.Response, body []byte) candidateOutcome {
	step.lifecycle.finalizeNeutral()

	r.failover.lastError = fmt.Errorf("上游模型暂时满载")
	r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: body}
	// 模型容量状态：即使后续重试耗尽，渠道结束原因也是中性。
	r.failover.markNeutralTermination()
	candidate := step.baseURL + "\x00" + step.apiKey
	canRetry := step.retries.CanRetryCandidate(candidate, r.Context.Request.Context())
	step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: "model_capacity", errorMessage: string(body), retried: canRetry})
	if canRetry {
		retryCount := step.retries.RecordCandidateRetry(candidate)
		log.Printf("[%s-Capacity] 模型暂时满载，使用同一 BaseURL 和 Key 重试 (%d/%d)", r.APIType, retryCount, defaultMaxSameCandidateRetries)
		return candidateRetry()
	}
	step.retries.MarkKeyFailed(step.apiKey)
	return candidateRetry()
}

// handleRateLimited 在完整读取拒绝响应后决定是否重建。冷却只由发送出口登记。
func (r *allKeysRunner) handleRateLimited(step candidateAttempt, resp *http.Response, rejection upstreamRejection) candidateOutcome {
	ctx := r.Context.Request.Context()
	r.Context.State.sawRateLimit = true
	cooldown := r.ConfigManager.RetryCooldown(ctx, step.upstream, step.apiKey)
	if cooldown.Removed && cooldown.Until.IsZero() {
		// 读体期间配置移除了组合，保留响应头到达时的截止时间。
		cooldown.Until = currentAvailabilityObservation(r.Context).retryAfterUntil
		cooldown.Source = "removed"
	}
	failure := &FailoverError{Status: resp.StatusCode, Body: rejection.body, retryAt: cooldown.Until}
	candidate := step.baseURL + "\x00" + step.apiKey
	kind, errorType := rejection.failure.Kind, rejection.failure.Reason
	decision := "retry"
	switch kind {
	case upstreamreq.ErrorRequestRejected:
		decision = "request_rejected"
	case upstreamreq.ErrorCredential:
		decision = "credential_or_quota"
	case upstreamreq.ErrorModelUnsupported:
		decision = "model_unsupported"
	default:
		if cooldown.Removed {
			decision = "candidate_removed"
		} else if cooldown.ExceedsBudget {
			decision = "cooldown_exceeds_budget"
		} else if step.upstream.Ignore429 && r.Context.State.rateLimits != nil && !r.isFreeAttempt() {
			switch errorType {
			case "rate_limit", "model_capacity", "upstream_overloaded":
				decision = "next_round"
			default:
				decision = "non_retryable"
			}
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
	if step.upstream.Ignore429 {
		step.lifecycle.finalizeRateLimited()
	} else {
		step.lifecycle.finalizeNeutral()
	}
	step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: errorType, errorMessage: message, retried: decision == "retry" || decision == "next_round"})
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
		if decision == "next_round" {
			r.Context.State.rateLimits.schedule(r.rateLimitTarget(step.baseURL), step.apiKey, step.retries.sameCandidateRetries[candidate])
		} else if !step.upstream.Ignore429 {
			r.failover.markNeutralTermination()
		}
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
			step.finish(attemptResult{status: attemptFailed, statusCode: upstreamNetworkFailure(readErr).Status, errorType: httpclient.BodyErrorType(readErr, "read_body"), errorMessage: readErr.Error(), retried: true})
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
			failure := upstreamreq.ClassifyResponseFailure(resp.StatusCode, sniff)
			if r.MarkURLFailure != nil && failure.EndpointFailure {
				r.MarkURLFailure(step.baseURL)
			}
			step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusBadGateway, errorType: failure.Reason, errorMessage: string(sniff), retried: true})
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

// retryCompatibility 只对明确拒绝的响应尝试下一种兼容策略，每种最多一次。
func (r *allKeysRunner) retryCompatibility(step candidateAttempt, resp *http.Response, rejection upstreamRejection) (*http.Response, upstreamRejection, candidateOutcome) {
	up := step.upstream
	apiType := r.APIType
	var outcome candidateOutcome
	// 成功或已决定候选去留时结束。只有收到新的完整拒绝响应才继续判定。
	retry := func(requestBody []byte, restoreAfter bool, thinkingRepair string) bool {
		RestoreRequestBody(r.Context, requestBody)
		if restoreAfter {
			defer RestoreRequestBody(r.Context, r.RequestBody)
		}
		resp, outcome = r.prepareAndSend(&step, thinkingRepair)
		if outcome.action != candidateContinue || resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return true
		}
		var err error
		rejection, err = readUpstreamErrorBody(resp)
		if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
			outcome = step.cancelResponse(resp.StatusCode, cancelErr)
			return true
		}
		if err != nil {
			// 不能用首次拒绝的状态或不完整的重试正文继续判定。
			err = fmt.Errorf("读取重试响应体失败: %w", err)
			step.finish(attemptResult{status: attemptFailed, statusCode: upstreamNetworkFailure(err).Status, errorType: httpclient.BodyErrorType(err, "read_body"), errorMessage: err.Error(), retried: true})
			outcome = step.failAddress(err)
			return true
		}
		outcome = r.handleRejection(step, resp, rejection)
		return outcome.action != candidateContinue
	}

	if !up.DisablePromptCacheKey && IsPromptCacheKeyUnsupported(resp.StatusCode, rejection.body) {
		log.Printf("[%s-ChannelCapability] 渠道 %s 不支持 prompt_cache_key，移除后使用同一 key 重试一次", apiType, up.Name)
		r.capabilities.disablePromptCacheKey = true
		up.DisablePromptCacheKey = true
		if err := r.ConfigManager.MarkPromptCacheKeyUnsupported(string(r.Kind), up.ID); err != nil {
			log.Printf("[%s-ChannelCapability] 持久化 prompt_cache_key 能力失败: %v", apiType, err)
		}
		if retry(r.RequestBody, false, "") {
			return resp, upstreamRejection{}, outcome
		}
	}

	// 只有历史原文可恢复时才重试，历史缺失由准备阶段返回请求错误。
	if (r.Kind == scheduler.ChannelKindMessages || r.Kind == scheduler.ChannelKindResponses) && up.ServiceType == "openai" && !up.RequireReasoningContent && IsReasoningContentRequired(resp.StatusCode, rejection.body) {
		log.Printf("[%s-ChannelCapability] 渠道 %s 要求完整 reasoning_content，校验原文后准备同 key 重试", apiType, up.Name)
		r.capabilities.requireReasoningContent = true
		up.RequireReasoningContent = true
		if err := r.ConfigManager.MarkReasoningContentRequired(string(r.Kind), up.ID); err != nil {
			log.Printf("[%s-ChannelCapability] 持久化 reasoning_content 能力失败: %v", apiType, err)
		}
		if retry(r.RequestBody, false, "") {
			return resp, upstreamRejection{}, outcome
		}
	}

	// 某些 Responses 中转直接检查原始 JSON 字节，转义时保持解码值不变。
	if r.Kind == scheduler.ChannelKindResponses && up.ServiceType == "responses" && upstreamreq.IsContentPolicyErrorBody(rejection.body) {
		escaped, changed, err := buildContentPolicyCompatibilityBody(r.RequestBody)
		if err != nil {
			log.Printf("[%s-ContentPolicy] 构建等价 JSON 转义请求失败: %v", apiType, err)
		} else if changed {
			log.Printf("[%s-ContentPolicy] 使用等价 JSON Unicode 转义在同一渠道重试一次", apiType)
			if retry(escaped, true, "") {
				return resp, upstreamRejection{}, outcome
			}
		}
	}

	// 只有 Messages 直连的参数拒绝可直接映射回原请求，且每次只修一类错误。
	if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) &&
		r.Kind == scheduler.ChannelKindMessages && up.ServiceType == "claude" && !compactionRequest(r.Context).Native() && !converters.HasChannelReasoningOverride(up) {
		updated, operation, err := rectifyThinking(r.RequestBody, rejection.body, up.ExtraParams, resp.Request)
		if err != nil {
			log.Printf("[%s-Rectifier] 跳过思考整流，保留上游响应: %v", apiType, err)
		} else if operation != "" {
			log.Printf("[%s-Rectifier] %s后在同一渠道重试一次", apiType, operation)
			if retry(updated, true, operation) {
				return resp, upstreamRejection{}, outcome
			}
		}
	}

	if mediasanitizer.IsUnsupportedImageError(resp.StatusCode, rejection.body) {
		sanitized, modified, count := mediasanitizer.SanitizeImagesWithMarker(r.RequestBody)
		if modified {
			log.Printf("[%s-MediaSanitizer] 捕获模型模态拒绝错误，已将 %d 处图片降级为纯文本占位符并在同一渠道重试", apiType, count)
			if retry(sanitized, true, "") {
				return resp, upstreamRejection{}, outcome
			}
		}
	}
	return resp, rejection, outcome
}

// 渠道覆盖的预算会在重建时再次生效，不能仅修改入口值后重复发送。
func rectifyThinking(body, rejection []byte, params map[string]string, sent *http.Request) ([]byte, string, error) {
	if rectifier.IsSignatureRejection(rejection) {
		if sent == nil || sent.GetBody == nil {
			return body, "", nil
		}
		replay, err := sent.GetBody()
		if err != nil {
			return body, "", err
		}
		defer replay.Close()
		wire, err := upstreamreq.ReadBufferedBody(&http.Request{Body: replay})
		if err != nil {
			return body, "", err
		}
		updated, applied, err := rectifier.RectifyThinkingSignature(body, rejection, wire)
		if applied {
			return updated, "思考签名整流", nil
		}
		return body, "", err
	}
	for _, field := range []string{"thinking", "thinking.type", "thinking.budget_tokens", "max_tokens"} {
		if _, overridden := params[field]; overridden {
			return body, "", nil
		}
	}
	updated, applied, err := rectifier.RectifyThinkingBudget(body, rejection)
	if applied {
		return updated, "思考预算整流", nil
	}
	return body, "", err
}
