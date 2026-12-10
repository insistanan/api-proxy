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
	"insistanan/api-proxy/internal/storage/logger"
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

// candidateOutcome 表示单次候选尝试之后的走向。
type candidateOutcome struct {
	result   UpstreamAttemptResult
	done     bool
	retry    bool
	breakURL bool
}

func candidateDone(result UpstreamAttemptResult) candidateOutcome {
	return candidateOutcome{result: result, done: true}
}

func candidateRetry() candidateOutcome {
	return candidateOutcome{retry: true}
}

func candidateBreakURL() candidateOutcome {
	return candidateOutcome{breakURL: true}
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
				return newUpstreamAttemptResult(true, "", 0, nil, nil, runner.Context.Request.Context().Err()).withHealth(channelHealthNeutral)
			}
		}
	}
	return runner.finishCandidates()
}

// newAllKeysRunner 完成预检、准入和探测模式判定。
// 返回的 ok=false 表示已有最终结果，调用方直接返回。
func newAllKeysRunner(a UpstreamAttempt) (*allKeysRunner, UpstreamAttemptResult, bool) {

	if a.Upstream != nil && (len(a.Upstream.GetAllBaseURLs()) == 0 || len(a.Upstream.GetEnabledAPIKeys()) == 0 || len(a.URLResults) == 0) {
		return nil, newUpstreamAttemptResult(false, "", 0, nil, nil, fmt.Errorf("渠道没有启用的 URL 或 API 密钥")).withHealth(channelHealthNeutral), false
	}
	preflight, valid, err := a.prepareAllKeys()
	if err != nil {
		// 本地配置错误（如代理解析失败）：中性结束，显式返回内部错误。
		return nil, newUpstreamAttemptResult(false, "", 0, nil, nil, err).withHealth(channelHealthNeutral), false
	}
	if !valid {
		// 没有可尝试的候选（无 Key / 缺回调等）：不产生渠道健康结论。
		return nil, newUpstreamAttemptResult(false, "", 0, nil, nil, nil), false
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
		return nil, newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral), false
	}

	limit := a.Upstream.BranchConcurrencyLimit()
	if latest, ok := a.ConfigManager.FindChannelByID(a.Upstream.ID); ok {
		limit = latest.Upstream.BranchConcurrencyLimit()
	}
	// 先原子占用分支额度，再做转换和视觉层等准备；重试共用同一份额度。
	release, err := a.ChannelScheduler.AdmitChannelConversation(a.Kind, a.Upstream.ID, a.LogContext.ConversationID, a.Context.State.BranchKey, limit)
	if err != nil {
		a.beginAvailabilityObservation(a.Upstream, "")
		a.Context.Request = a.Context.Request.WithContext(logger.ContextWithAttemptID(a.Context.Request.Context(), nextAttemptLogID("attempt")))
		finishAttempt(a.Context, a.LogContext, a.Upstream, a.APIType, runner.requestLogID, runner.URLResults[0].URL, "", "failed",
			http.StatusServiceUnavailable, false, time.Now(), "channel_branch_capacity", err.Error(), true, a.IsStream, nil)
		return nil, localAdmissionResult(a.Context, err, true), false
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
			return newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral), true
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
		if outcome.done {
			return outcome.result, true
		}
		if outcome.breakURL {
			break
		}
		if attempt+1 < retryState.MaxRetries() {
			if !sleepWithContextJitter(r.Context.Request.Context(), 100*time.Millisecond, 150*time.Millisecond) {
				return newUpstreamAttemptResult(true, "", 0, nil, nil, r.Context.Request.Context().Err()).withHealth(channelHealthNeutral), true
			}
		}
	}

	// 当前 BaseURL 的所有 Key 都失败，记录并尝试下一个 BaseURL
	if r.EnvConfig.ShouldLog("info") && urlIdx < len(r.URLResults)-1 {
		log.Printf("[%s-BaseURL] BaseURL %d/%d 所有 Key 失败，切换到下一个 BaseURL", r.APIType, urlIdx+1, len(r.URLResults))
	}
	return UpstreamAttemptResult{}, false
}

// tryCandidate 完成一次“选 Key 之后”的完整尝试：准备请求、发送、分类响应。
func (r *allKeysRunner) tryCandidate(currentBaseURL string, originalIdx int, apiKey string, attemptStart time.Time, retryState *candidateRetryState) candidateOutcome {
	// 使用深拷贝避免并发修改问题
	upstreamCopy := r.prepareCandidateUpstream(currentBaseURL, r.capabilities)
	req, prepareStage, err := r.buildPreparedAttemptRequest(upstreamCopy, apiKey)
	if outcome, handled := r.handlePrepareFailure(req, prepareStage, err, currentBaseURL, apiKey, attemptStart, retryState); handled {
		return outcome
	}

	// 请求准备成功后再启动请求画像。
	lifecycle := r.startAttemptLifecycle(currentBaseURL, apiKey)
	step := candidateAttempt{
		attempt:          r.UpstreamAttempt,
		baseURL:          currentBaseURL,
		apiKey:           apiKey,
		originalURLIndex: originalIdx,
		startedAt:        attemptStart,
		requestLogID:     r.requestLogID,
		upstream:         upstreamCopy,
		lifecycle:        &lifecycle,
		failover:         &r.failover,
		retries:          retryState,
	}

	req = AttachRequestLogID(r.Context, req)
	req = req.WithContext(r.ConfigManager.UpstreamRequestContext(req.Context(), upstreamCopy, apiKey))
	req = r.observeAvailabilityRequest(req)
	resp, err := SendRequest(req, upstreamCopy, r.EnvConfig, r.IsStream, r.APIType, r.proxyURL, r.Permit, r.RequestTimeoutOverride)
	r.observeAvailabilityResponse(resp)
	if err != nil {
		return r.handleSendError(err, upstreamCopy, lifecycle, currentBaseURL, apiKey, attemptStart, retryState)
	}

	// 收到响应头，性能画像记录首字节时间
	if pm := lifecycle.profiles; pm != nil {
		pm.RecordFirstByte(lifecycle.observation.ProfileRequestID)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		nextResp, outcome, deliver := r.handleErrorResponse(step, resp, attemptStart)
		if !deliver {
			return outcome
		}
		resp = nextResp
	}
	return r.deliverSuccess(step, resp, attemptStart)
}

// handlePrepareFailure 处理候选请求准备阶段的失败。
// handled=false 表示没有错误，可以继续发送。
func (r *allKeysRunner) handlePrepareFailure(req *http.Request, prepareStage string, err error, currentBaseURL, apiKey string, attemptStart time.Time, retryState *candidateRetryState) (candidateOutcome, bool) {
	if err == nil {
		return candidateOutcome{}, false
	}
	defer closeRequestBody(r.APIType, req)

	if r.Context.Request.Context().Err() != nil {
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, r.Context.Request.Context().Err()).withHealth(channelHealthNeutral)), true
	}
	if upstreamcontrol.IsLocalError(err) {
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			http.StatusServiceUnavailable, false, attemptStart, "local_admission", err.Error(), true, r.IsStream, nil)
		if skipLocalAdmissionCandidate(err, &r.failover, retryState, apiKey) {
			return candidateRetry(), true
		}
		return candidateDone(localAdmissionResult(r.Context, err, false)), true
	}
	if prepareStage == "build_request" {
		return r.handleBuildRequestFailure(err, currentBaseURL, apiKey, attemptStart, retryState)
	}

	if prepareStage == "content_safety" {
		status := handleContentSafetyPreparationError(r.Context, r.APIType, err)
		attemptStatus := "failed"
		if status == http.StatusForbidden {
			attemptStatus = "blocked"
		}
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, attemptStatus,
			status, false, attemptStart, prepareStage, err.Error(), false, r.IsStream, nil)
		// 内容安全准备失败：本地检查系统问题，中性结束。
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral)), true
	}

	if prepareStage == "image_compress" {
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			http.StatusInternalServerError, false, attemptStart, prepareStage, err.Error(), false, r.IsStream, nil)
		r.Context.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error(), "code": "IMAGE_COMPRESS_ERROR"})
		// 本地改写失败与渠道无关，中性结束。
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral)), true
	}

	status, code := visionlayer.ErrorResponse(err)
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
		status, false, attemptStart, "vision_layer", err.Error(), true, r.IsStream, nil)
	if r.ConfigManager.GetFuzzyModeEnabledForProtocol(string(r.Kind)) && r.ChannelScheduler.GetActiveChannelCountForModel(r.Kind, r.LogContext.Model) > 1 {
		body := codec.MustMarshal(payload)
		// 视觉层本地失败：中性结束，交给外层换渠道。
		return candidateDone(newUpstreamAttemptResult(false, "", 0, &FailoverError{Status: status, Body: body}, nil, err).withHealth(channelHealthNeutral)), true
	}
	r.Context.JSON(status, payload)
	return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral)), true
}

func (r *allKeysRunner) handleBuildRequestFailure(err error, currentBaseURL, apiKey string, attemptStart time.Time, retryState *candidateRetryState) (candidateOutcome, bool) {
	if types.IsUnsupportedProtocol(err) {
		body := codec.MustMarshal(map[string]any{"error": map[string]any{"message": err.Error(), "type": "unsupported_protocol", "code": "unsupported_protocol"}})
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			http.StatusBadRequest, false, attemptStart, "unsupported_protocol", err.Error(), true, r.IsStream, nil)
		// 更换 Key 或 URL 不能补齐协议能力；交给模型层的其他目标渠道。
		return candidateDone(newUpstreamAttemptResult(false, "", 0, &FailoverError{Status: http.StatusBadRequest, Body: body}, nil, err).withHealth(channelHealthNeutral)), true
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
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			status, false, attemptStart, errorType, err.Error(), false, r.IsStream, nil)
		r.Context.JSON(status, map[string]any{"error": map[string]any{"message": err.Error(), "type": errorType, "code": errorType}})
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral)), true
	}

	r.failover.lastError = err
	retryState.MarkKeyFailed(apiKey)
	r.ChannelScheduler.RecordFailure(currentBaseURL, apiKey, r.LogContext.ChannelIndex, r.Kind)
	finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
		0, false, attemptStart, "build_request", err.Error(), true, r.IsStream, nil)
	return candidateRetry(), true
}

func (r *allKeysRunner) handleSendError(err error, upstreamCopy *config.UpstreamConfig, lifecycle attemptLifecycle, currentBaseURL, apiKey string, attemptStart time.Time, retryState *candidateRetryState) candidateOutcome {
	if upstreamcontrol.IsLocalError(err) {
		lifecycle.finalizeNeutral()
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			http.StatusServiceUnavailable, false, attemptStart, "local_admission", err.Error(), true, r.IsStream, nil)
		if skipLocalAdmissionCandidate(err, &r.failover, retryState, apiKey) {
			return candidateRetry()
		}
		return candidateDone(localAdmissionResult(r.Context, err, false))
	}

	r.failover.lastError = err
	// 区分客户端取消和真实渠道故障（统一口径）
	if isClientSideError(err) {
		// 客户端取消：不计入失败，不触发 failover
		lifecycle.finalizeClientCancelled()
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "cancelled",
			0, false, attemptStart, "client_cancelled", err.Error(), false, r.IsStream, nil)
		log.Printf("[%s-Cancel] 请求已取消（SendRequest 阶段）", r.APIType)
		// 客户端明确取消：中性结束，立即停止。
		return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral))
	}

	if isTransportError(err) {
		// BaseURL/网络传输层错误（DNS、连接拒绝、TLS 握手、超时等）：
		// 换同 URL 下的其他 Key 无法恢复，直接跳过该 BaseURL 剩余 Key，且不污染单个 Key 指标。
		lifecycle.finalizeFailed()
		if r.MarkURLFailure != nil {
			r.MarkURLFailure(currentBaseURL)
		}
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			0, false, attemptStart, "network", err.Error(), true, r.IsStream, nil)
		log.Printf("[%s-BaseURL] 警告: 传输层错误，跳过当前 BaseURL 剩余 Key: %v", r.APIType, err)
		return candidateBreakURL()
	}

	// 真实渠道故障：计入失败，继续 failover
	retryState.MarkKeyFailed(apiKey)
	r.ConfigManager.MarkKeyAsFailed(upstreamCopy, apiKey, r.APIType)
	lifecycle.finalizeFailed()
	if r.MarkURLFailure != nil {
		r.MarkURLFailure(currentBaseURL)
	}
	finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
		0, false, attemptStart, "network", err.Error(), true, r.IsStream, nil)
	log.Printf("[%s-Key] 警告: API密钥失败: %v", r.APIType, err)
	return candidateRetry()
}

// handleErrorResponse 处理非 2xx 响应。
// deliver=true 时返回的 resp 可能是兼容重试成功后的新响应，继续交给成功交付。
func (r *allKeysRunner) handleErrorResponse(step candidateAttempt, resp *http.Response, attemptStart time.Time) (*http.Response, candidateOutcome, bool) {
	currentBaseURL := step.baseURL
	apiKey := step.apiKey

	respBodyBytes, readErr := readUpstreamErrorBody(resp)
	if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
		step.lifecycle.finalizeClientCancelled()
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "cancelled",
			resp.StatusCode, false, attemptStart, "client_cancelled", cancelErr.Error(), false, r.IsStream, nil)
		return nil, candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, cancelErr).withHealth(channelHealthNeutral)), false
	}
	if readErr != nil {
		// 响应体读取中断：连接已不可靠，按渠道网络故障处理，
		// 不把截断 body 用于错误分类或回给客户端。
		r.failover.lastError = fmt.Errorf("读取上游错误响应体失败: %w", readErr)
		step.retries.MarkKeyFailed(apiKey)
		r.ConfigManager.MarkKeyAsFailed(step.upstream, apiKey, r.APIType)
		step.lifecycle.finalizeFailed()
		if r.MarkURLFailure != nil {
			r.MarkURLFailure(currentBaseURL)
		}
		finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
			http.StatusBadGateway, false, attemptStart, "read_body", readErr.Error(), true, r.IsStream, nil)
		log.Printf("[%s-Key] 警告: 读取上游错误响应体失败 (状态: %d)，尝试下一个密钥: %v", r.APIType, resp.StatusCode, readErr)
		return nil, candidateRetry(), false
	}
	r.rememberAvailabilityFailure(resp, respBodyBytes)

	if handled, outcome := r.handleModelCapacity(step, resp, respBodyBytes, attemptStart); handled {
		return nil, outcome, false
	}
	if handled, outcome := r.handleRateLimited(step, resp, respBodyBytes, attemptStart); handled {
		return nil, outcome, false
	}

	var aborted *UpstreamAttemptResult
	var retrySucceeded bool
	resp, respBodyBytes, retrySucceeded, aborted = step.retryCompatibility(resp, respBodyBytes, r.proxyURL, &r.capabilities)
	if aborted != nil {
		if skipLocalAdmissionCandidate(aborted.LastError, &r.failover, step.retries, apiKey) {
			return nil, candidateRetry(), false
		}
		return nil, candidateDone(*aborted), false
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
			finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
				resp.StatusCode, false, attemptStart, decision.errorType, string(respBodyBytes), true, r.IsStream, nil)
			log.Printf("[%s-ContentPolicy] 渠道 %s 拒绝请求，跳过当前渠道", r.APIType, r.Upstream.Name)
			// 内容审核拒绝：中性结束；重试决定由外层按协议的审核转移规则处理。
			return nil, candidateDone(newUpstreamAttemptResult(false, "", 0, r.failover.lastFailoverError, nil, r.failover.lastError).withHealth(channelHealthNeutral)), false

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
			finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
				resp.StatusCode, false, attemptStart, decision.errorType, string(respBodyBytes), true, r.IsStream, nil)
			return nil, candidateRetry(), false

		case upstreamFailureRespond:
			// 非 failover 错误，记录失败指标后返回（请求已处理）。
			// 注意：lifecycle 记的是 Key 级指标；渠道级健康结果为中性
			// （请求参数/尺寸等错误与渠道健康无关）。
			step.lifecycle.finalizeFailed()
			finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, currentBaseURL, apiKey, "failed",
				resp.StatusCode, false, attemptStart, decision.errorType, string(respBodyBytes), false, r.IsStream, nil)
			restoredBody, restoreErr := pipeline.RestoreAttachedResponseBody(r.Context, respBodyBytes)
			if restoreErr != nil {
				r.Context.JSON(http.StatusInternalServerError, map[string]any{"error": "敏感信息还原失败", "code": "CONTENT_SAFETY_HOOK_ERROR"})
				return nil, candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, restoreErr).withHealth(channelHealthNeutral)), false
			}
			r.Context.Data(resp.StatusCode, "application/json", restoredBody)
			return nil, candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, nil).withHealth(channelHealthNeutral)), false
		}
	}
	return resp, candidateOutcome{}, true
}

// handleModelCapacity 识别“模型暂时满载”并按中性结束处理。
func (r *allKeysRunner) handleModelCapacity(step candidateAttempt, resp *http.Response, body []byte, attemptStart time.Time) (bool, candidateOutcome) {
	if !IsUpstreamModelCapacityError(body) {
		return false, candidateOutcome{}
	}
	step.lifecycle.finalizeNeutral()

	r.failover.lastError = fmt.Errorf("上游模型暂时满载")
	r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: body}
	// 模型容量状态：即使后续重试耗尽，渠道结束原因也是中性。
	r.failover.markNeutralTermination()
	candidate := step.baseURL + "\x00" + step.apiKey
	canRetry := step.retries.CanRetryCandidate(candidate, r.Context.Request.Context())
	finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, step.baseURL, step.apiKey, "failed",
		resp.StatusCode, false, attemptStart, availability.ModelCapacity, string(body), canRetry, r.IsStream, nil)
	if canRetry {
		retryCount := step.retries.RecordCandidateRetry(candidate)
		log.Printf("[%s-Capacity] 模型暂时满载，使用同一 BaseURL 和 Key 重试 (%d/%d)", r.APIType, retryCount, defaultMaxSameCandidateRetries)
		return true, candidateRetry()
	}
	step.retries.MarkKeyFailed(step.apiKey)
	return true, candidateRetry()
}

// handleRateLimited 处理可重试的 429。
// 429 的组合冷却已由发送出口按 Retry-After 登记；重试重新进入 FIFO。
func (r *allKeysRunner) handleRateLimited(step candidateAttempt, resp *http.Response, body []byte, attemptStart time.Time) (bool, candidateOutcome) {
	if resp.StatusCode != http.StatusTooManyRequests || upstreamreq.IsNonRetryableUpstreamErrorBody(body) {
		return false, candidateOutcome{}
	}
	finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, step.baseURL, step.apiKey, "failed",
		resp.StatusCode, false, attemptStart, "upstream", string(body), true, r.IsStream, nil)
	candidate := step.baseURL + "\x00" + step.apiKey
	if step.retries.CanRetryCandidate(candidate, r.Context.Request.Context()) {
		retryCount := step.retries.RecordCandidateRetry(candidate)
		log.Printf("[%s-RateLimit] 渠道 %s 收到 429，释放名额后按 Retry-After 重新排队 (%d/1)", r.APIType, r.Upstream.Name, retryCount)
		step.lifecycle.finalizeNeutral()
		RestoreRequestBody(r.Context, r.RequestBody)
		return true, candidateRetry()
	}
	step.lifecycle.finalizeNeutral()
	r.failover.lastError = fmt.Errorf("上游限流冷却中")
	r.failover.lastFailoverError = &FailoverError{Status: resp.StatusCode, Body: body}
	r.failover.markNeutralTermination()
	step.retries.MarkKeyFailed(step.apiKey)
	return true, candidateRetry()
}

// deliverSuccess 处理已确认可交付的响应：quota 降级、2xx 错误信封嗅探和交付。
func (r *allKeysRunner) deliverSuccess(step candidateAttempt, resp *http.Response, attemptStart time.Time) candidateOutcome {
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
				step.lifecycle.finalizeClientCancelled()
				finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, step.baseURL, step.apiKey, "cancelled",
					resp.StatusCode, false, attemptStart, "client_cancelled", cancelErr.Error(), false, r.IsStream, nil)
				return candidateDone(newUpstreamAttemptResult(true, "", 0, nil, nil, cancelErr).withHealth(channelHealthNeutral))
			}
			r.failover.lastError = readErr
			r.failover.lastFailoverError = &FailoverError{Status: http.StatusBadGateway, Body: []byte(`{"error":"读取上游响应失败"}`)}
			step.retries.MarkKeyFailed(step.apiKey)
			r.ConfigManager.MarkKeyAsFailed(step.upstream, step.apiKey, r.APIType)
			step.lifecycle.finalizeFailed()
			if r.MarkURLFailure != nil {
				r.MarkURLFailure(step.baseURL)
			}
			finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, step.baseURL, step.apiKey, "failed",
				resp.StatusCode, false, attemptStart, "read_body", readErr.Error(), true, r.IsStream, nil)
			log.Printf("[%s-Key] 警告: 读取上游响应体失败 (状态: %d)，尝试下一个密钥: %v", r.APIType, resp.StatusCode, readErr)
			return candidateRetry()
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
			finishAttempt(r.Context, r.LogContext, r.Upstream, r.APIType, r.requestLogID, step.baseURL, step.apiKey, "failed",
				http.StatusBadGateway, false, attemptStart, "error_envelope", string(sniff), true, r.IsStream, nil)
			log.Printf("[%s-Envelope] 渠道 %s 返回 2xx 错误信封，尝试下一个密钥", r.APIType, r.Upstream.Name)
			return candidateRetry()
		}
		// 非命中：body 原样放回，HandleSuccess 正常消费。
		if sniffComplete {
			r.closeBody(resp)
			resp.Body = io.NopCloser(bytes.NewReader(sniff))
		}
	}

	result, retry := step.deliverResponse(resp)
	if retry {
		return candidateRetry()
	}
	return candidateDone(result)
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
	return newUpstreamAttemptResult(false, "", 0, r.failover.lastFailoverError, nil, r.failover.lastError).withHealth(health)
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
