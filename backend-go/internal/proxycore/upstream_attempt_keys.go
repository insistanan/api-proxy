// 单渠道 Key/BaseURL 重试编排；候选准备、兼容重试和响应交付按阶段委托。
package proxycore

import (
	"bytes"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/visionlayer"
	"io"
	"log"
	"net/http"
	"time"
)

// allKeysRunner 承载一次渠道内重试的全部可变状态。
// URL 循环、Key 选择、单次候选尝试和结果归类各自成为方法，
// 避免把候选准备、传输错误和上游错误揉在同一个函数里。
type allKeysRunner struct {
	UpstreamAttempt

	proxyURL       string
	requestLogID   string
	capabilities   upstreamCapabilityState
	failover       upstreamFailoverState
	forceProbeMode bool
	release        func()
}

type candidateAction uint8

const (
	candidateContinue candidateAction = iota
	candidateNextKey
	candidateNextURL
	candidateComplete
)

type candidateOutcome struct {
	action candidateAction
	result UpstreamAttemptResult
}

func candidateDone(result UpstreamAttemptResult) candidateOutcome {
	return candidateOutcome{action: candidateComplete, result: result}
}

func candidateRetry() candidateOutcome {
	return candidateOutcome{action: candidateNextKey}
}

func candidateBreakURL() candidateOutcome {
	return candidateOutcome{action: candidateNextURL}
}

func (a UpstreamAttempt) tryWithAllKeys() UpstreamAttemptResult {
	runner, result, ok := newAllKeysRunner(a)
	if !ok {
		return result
	}
	defer runner.release()

	for urlIdx, urlResult := range runner.URLResults {
		if result, done := runner.runURL(urlIdx, urlResult); done {
			return result
		}
		if urlIdx < len(runner.URLResults)-1 {
			if !sleepWithContextJitter(runner.Context.Request.Context(), 150*time.Millisecond, 200*time.Millisecond) {
				return handledNeutral(runner.Context.Request.Context().Err())
			}
		}
	}
	return runner.finishCandidates()
}

// newAllKeysRunner 完成预检、准入和探测模式判定。
// 返回的 ok=false 表示已有最终结果，调用方直接返回。
func newAllKeysRunner(a UpstreamAttempt) (*allKeysRunner, UpstreamAttemptResult, bool) {

	preflight, valid, err := a.prepareAllKeys()
	if err != nil {
		// 本地配置错误（如代理解析失败）：中性结束，显式返回内部错误。
		return nil, UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral}, false
	}
	if !valid {
		// 没有可尝试的候选（无 Key / 缺回调等）：不产生渠道健康结论。
		return nil, UpstreamAttemptResult{}, false
	}

	runner := &allKeysRunner{
		UpstreamAttempt: a,
		proxyURL:        preflight.proxyURL,
		failover:        newUpstreamFailoverState(),
		capabilities:    newUpstreamCapabilityState(a.Upstream),
	}
	runner.URLResults = preferConversationBaseURL(a.ChannelScheduler, a.EnvConfig, a.APIType, a.LogContext, a.URLResults)
	runner.requestLogID = BindRequestLogID(a.Context)

	if err := a.Context.Request.Context().Err(); err != nil {
		return nil, handledNeutral(err), false
	}

	limit := a.Upstream.BranchConcurrencyLimit()
	if latest, ok := a.ConfigManager.FindChannelByID(a.Upstream.ID); ok {
		limit = latest.Upstream.BranchConcurrencyLimit()
	}
	// 先占用分支额度，再做转换和视觉层等准备；重试共用同一份额度。新分支满额时在此排队。
	admitStart := time.Now()
	release, err := a.ChannelScheduler.AdmitChannelConversation(a.Context.Request.Context(), a.Kind, a.Upstream.ID, a.LogContext.ConversationID, a.Context.State.BranchKey, limit)
	if err != nil {
		if cancelErr := a.Context.Request.Context().Err(); cancelErr != nil {
			return nil, handledNeutral(cancelErr), false
		}
		a.beginAvailabilityObservation(a.Upstream, "")
		// 只有排队已满才换候选渠道；已等满超时的请求直接返回，不到下一个渠道重新排队。
		failover := !errors.Is(err, scheduler.ErrBranchQueueTimeout)
		a.finish(runner.URLResults[0].URL, "", runner.requestLogID, admitStart,
			attemptResult{status: attemptFailed, statusCode: http.StatusServiceUnavailable, errorType: "channel_branch_capacity", errorMessage: err.Error(), retried: failover})
		return nil, localAdmissionResult(a.Context, err, failover), false
	}
	runner.release = release

	// 强制探测模式：基于本次优先尝试的 BaseURL 判断（避免 BaseURL/BaseURLs 不一致导致误判）
	runner.forceProbeMode = AreAllKeysSuspended(a.MetricsManager, runner.URLResults[0].URL, a.Upstream.GetEnabledAPIKeys(), a.LogContext.ChannelIndex)
	if runner.forceProbeMode {
		log.Printf("[%s-ForceProbe] 渠道 %s 所有 Key 都被熔断，启用强制探测模式", a.APIType, a.Upstream.Name)
	}
	return runner, UpstreamAttemptResult{}, true
}

// runURL 遍历一个 BaseURL 下所有 Key；done=true 表示已有最终结果。
func (r *allKeysRunner) runURL(urlIdx int, urlResult urlhealth.Candidate) (UpstreamAttemptResult, bool) {
	currentBaseURL := urlResult.URL
	keySelection := r.Upstream.ForBaseURL(currentBaseURL)
	retryState := newCandidateRetryState(len(r.Upstream.APIKeys))

	for attempt := 0; attempt < retryState.MaxRetries(); attempt++ {
		if err := r.Context.Request.Context().Err(); err != nil {
			return handledNeutral(err), true
		}
		RestoreRequestBody(r.Context, r.RequestBody)
		ResetRequestLogFirstToken(r.Context)
		attemptStart := time.Now()

		apiKey, err := r.NextAPIKey(&keySelection, retryState.FailedKeys())
		if err != nil {
			// 候选选取耗尽不能覆盖已记录的具体失败原因（本地容量、构建请求等）。
			if r.failover.lastError == nil {
				r.failover.lastError = err
			}
			break // 当前 BaseURL 没有可用 Key，尝试下一个 BaseURL
		}
		// 免费渠道只有一个匿名槽位；已失败的槽位不再重复请求同一模型，交给模型层切换。
		if r.isFreeAttempt() && retryState.FailedKeys()[apiKey] {
			break
		}

		if !r.forceProbeMode && r.MetricsManager.ShouldSuspendKey(currentBaseURL, apiKey, r.LogContext.ChannelIndex) {
			retryState.MarkKeyFailed(apiKey)
			log.Printf("[%s-Circuit] 跳过熔断中的 Key: %s", r.APIType, codec.MaskAPIKey(apiKey))
			continue
		}
		if r.EnvConfig.ShouldLog("info") {
			log.Printf("[%s-Key] 使用API密钥: %s (BaseURL %d/%d, 尝试 %d/%d)",
				r.APIType, codec.MaskAPIKey(apiKey), urlIdx+1, len(r.URLResults), attempt+1, retryState.MaxRetries())
		}

		outcome := r.tryCandidate(currentBaseURL, urlResult.OriginalIdx, apiKey, attemptStart, retryState)
		if outcome.action == candidateComplete {
			return outcome.result, true
		}
		if outcome.action == candidateNextURL {
			break
		}
		if attempt+1 < retryState.MaxRetries() {
			if !sleepWithContextJitter(r.Context.Request.Context(), 100*time.Millisecond, 150*time.Millisecond) {
				return handledNeutral(r.Context.Request.Context().Err()), true
			}
		}
	}

	if r.EnvConfig.ShouldLog("info") && urlIdx < len(r.URLResults)-1 {
		log.Printf("[%s-BaseURL] BaseURL %d/%d 尝试结束，切换到下一个 BaseURL", r.APIType, urlIdx+1, len(r.URLResults))
	}
	return UpstreamAttemptResult{}, false
}

// tryCandidate 完成一次“选 Key 之后”的完整尝试：准备请求、发送、分类响应。
func (r *allKeysRunner) tryCandidate(currentBaseURL string, originalIdx int, apiKey string, attemptStart time.Time, retryState *candidateRetryState) candidateOutcome {
	// 使用深拷贝避免并发修改问题
	upstreamCopy := r.prepareCandidateUpstream(currentBaseURL, r.capabilities)
	step := candidateAttempt{
		attempt:          r.UpstreamAttempt,
		baseURL:          currentBaseURL,
		apiKey:           apiKey,
		originalURLIndex: originalIdx,
		startedAt:        attemptStart,
		requestLogID:     r.requestLogID,
		upstream:         upstreamCopy,
		failover:         &r.failover,
		retries:          retryState,
	}

	req, stage, err := r.buildPreparedAttemptRequest(upstreamCopy, apiKey)
	if err != nil {
		defer closeRequestBody(r.APIType, req)
		return r.handlePrepareFailure(step, stage, err)
	}
	lifecycle := r.startAttemptLifecycle(currentBaseURL, apiKey)
	step.lifecycle = &lifecycle

	req = AttachRequestLogID(r.Context, req)
	req = req.WithContext(r.ConfigManager.UpstreamRequestContext(req.Context(), upstreamCopy, apiKey))
	req = r.observeAvailabilityRequest(req)
	resp, err := SendRequest(req, upstreamCopy, r.EnvConfig, r.IsStream, r.APIType, r.proxyURL, r.Permit, r.RequestTimeoutOverride)
	r.observeAvailabilityResponse(resp)
	if err != nil {
		return r.handleSendError(step, err)
	}

	// 收到响应头，性能画像记录首字节时间
	if pm := lifecycle.profiles; pm != nil {
		pm.RecordFirstByte(lifecycle.observation.ProfileRequestID)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		nextResp, outcome := r.handleErrorResponse(step, resp)
		if outcome.action != candidateContinue {
			return outcome
		}
		resp = nextResp
	}
	return r.deliverSuccess(step, resp)
}

// handlePrepareFailure 处理候选请求准备阶段的失败。
func (r *allKeysRunner) handlePrepareFailure(step candidateAttempt, prepareStage string, err error) candidateOutcome {
	if r.Context.Request.Context().Err() != nil {
		return candidateDone(handledNeutral(r.Context.Request.Context().Err()))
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

	r.failover.lastError = err
	step.retries.MarkKeyFailed(step.apiKey)
	r.ChannelScheduler.RecordFailure(step.baseURL, step.apiKey, r.LogContext.ChannelIndex, r.Kind)
	step.finish(attemptResult{status: attemptFailed, errorType: "build_request", errorMessage: err.Error(), retried: true})
	return candidateRetry()
}

func (r *allKeysRunner) handleSendError(step candidateAttempt, err error) candidateOutcome {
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
	r.rememberAvailabilityFailure(resp, respBodyBytes)

	if outcome := r.handleModelCapacity(step, resp, respBodyBytes); outcome.action != candidateContinue {
		return nil, outcome
	}
	if outcome := r.handleRateLimited(step, resp, respBodyBytes); outcome.action != candidateContinue {
		return nil, outcome
	}

	var aborted *UpstreamAttemptResult
	var retrySucceeded bool
	resp, respBodyBytes, retrySucceeded, aborted = step.retryCompatibility(resp, respBodyBytes, r.proxyURL, &r.capabilities)
	if aborted != nil {
		if aborted.Health == channelHealthFailure {
			// 兼容重试已写入独立的请求日志，这里只收尾原候选。
			return nil, step.failAddress(aborted.LastError)
		}
		if skipLocalAdmissionCandidate(aborted.LastError, &r.failover, step.retries, apiKey) {
			return nil, candidateRetry()
		}
		return nil, candidateDone(*aborted)
	}

	if !retrySucceeded {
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

// handleRateLimited 处理可重试的 429。
// 429 的组合冷却已由发送出口按 Retry-After 登记；重试重新进入 FIFO。
func (r *allKeysRunner) handleRateLimited(step candidateAttempt, resp *http.Response, body []byte) candidateOutcome {
	if resp.StatusCode != http.StatusTooManyRequests || upstreamreq.IsNonRetryableUpstreamErrorBody(body) {
		return candidateOutcome{}
	}
	step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: "upstream", errorMessage: string(body), retried: true})
	candidate := step.baseURL + "\x00" + step.apiKey
	if step.retries.CanRetryCandidate(candidate, r.Context.Request.Context()) {
		retryCount := step.retries.RecordCandidateRetry(candidate)
		log.Printf("[%s-RateLimit] 渠道 %s 收到 429，释放名额后按 Retry-After 重新排队 (%d/1)", r.APIType, r.Upstream.Name, retryCount)
		step.lifecycle.finalizeNeutral()
		RestoreRequestBody(r.Context, r.RequestBody)
		return candidateRetry()
	}
	step.lifecycle.finalizeNeutral()
	r.failover.lastError = fmt.Errorf("上游限流冷却中")
	r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: body}
	r.failover.markNeutralTermination()
	step.retries.MarkKeyFailed(step.apiKey)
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
		// 非命中：body 原样放回，HandleSuccess 正常消费。
		if sniffComplete {
			r.closeBody(resp)
			resp.Body = io.NopCloser(bytes.NewReader(sniff))
		}
	}

	return step.deliverResponse(resp)
}

// finishCandidates 汇总所有 URL/Key 耗尽后的最终结果。
func (r *allKeysRunner) finishCandidates() UpstreamAttemptResult {
	if upstreamcontrol.IsLocalError(r.failover.lastError) {
		return localAdmissionResult(r.Context, r.failover.lastError,
			r.ConfigManager.GetFuzzyModeEnabledForProtocol(string(r.Kind)) && r.ChannelScheduler.GetActiveChannelCountForModel(r.Kind, r.LogContext.Model) > 1)
	}
	// 候选耗尽的最终健康结果：发生过明确中性结束原因（容量、审核
	// 兼容重试失败）时按中性记账；否则为可重试真实故障耗尽候选。
	health := channelHealthFailure
	if r.failover.neutralTermination {
		health = channelHealthNeutral
	}
	return UpstreamAttemptResult{FailoverError: r.failover.lastFailoverError, LastError: r.failover.lastError, Health: health}
}

func (r *allKeysRunner) closeBody(resp *http.Response) {
	if err := resp.Body.Close(); err != nil {
		log.Printf("[%s-Body] 警告: 关闭上游响应体失败: %v", r.APIType, err)
	}
}

// closeRequestBody 关闭未发送成功的请求体；失败只记录日志。
func closeRequestBody(apiType string, req *http.Request) {
	if req == nil || req.Body == nil {
		return
	}
	if err := req.Body.Close(); err != nil {
		log.Printf("[%s-Body] 警告: 关闭上游请求体失败: %v", apiType, err)
	}
}
