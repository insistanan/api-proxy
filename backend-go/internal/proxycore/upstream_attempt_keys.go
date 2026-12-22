// 单渠道 Key/BaseURL 重试编排；候选准备、兼容重试和响应交付按阶段委托。
package proxycore

import (
	"errors"
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/codec"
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
	attempted      bool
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
	result = runner.runCandidates()
	result.Attempted = runner.attempted
	return result
}

func (runner *allKeysRunner) runCandidates() UpstreamAttemptResult {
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
	proxyURL, err := a.prepareAllKeys()
	if err != nil {
		return nil, UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral}, false
	}

	runner := &allKeysRunner{
		UpstreamAttempt: a,
		proxyURL:        proxyURL,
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
		errorType := "channel_branch_capacity"
		if !failover {
			errorType = "channel_branch_timeout"
		}
		a.finish(runner.URLResults[0].URL, "", runner.requestLogID, admitStart,
			attemptResult{status: attemptFailed, statusCode: http.StatusServiceUnavailable, errorType: errorType, errorMessage: err.Error(), retried: failover})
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
		if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
			return handledNeutral(cancelErr), true
		}
		if err != nil {
			// 尚未选出候选时保留选取错误，后续耗尽不能覆盖具体的失败原因。
			if !r.attempted && r.failover.preparationErr == nil {
				r.failover.preparationErr = err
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
		// 模型和渠道轮换也可能再次选中已限流的组合。首次请求仍只在发送时准入。
		if r.Context.State.sawRateLimit && r.ConfigManager.RetryCooldown(r.Context.Request.Context(), &keySelection, apiKey).ExceedsBudget {
			skipLocalAdmissionCandidate(upstreamcontrol.ErrCooldown, &r.failover, retryState, apiKey)
			log.Printf("[%s-RateLimit] 冷却超过剩余等待预算，跳过请求构建", r.APIType)
			continue
		}
		if r.EnvConfig.ShouldLog("info") {
			log.Printf("[%s-Key] 使用API密钥: %s (BaseURL %d/%d, 尝试 %d/%d)",
				r.APIType, codec.MaskAPIKey(apiKey), urlIdx+1, len(r.URLResults), attempt+1, retryState.MaxRetries())
		}

		r.attempted = true
		outcome := r.tryCandidate(currentBaseURL, urlResult.OriginalIdx, apiKey, attemptStart, retryState)
		if outcome.action == candidateComplete {
			return outcome.result, true
		}
		if outcome.action == candidateNextURL {
			break
		}
		// 最后一个 Key 已因限流被排除时，避免把剩余客户端预算耗在空轮换上。
		if r.Context.State.sawRateLimit && len(retryState.failedKeys) >= len(keySelection.GetEnabledAPIKeys()) {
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

	resp, outcome := r.prepareAndSend(&step, "")
	if outcome.action != candidateContinue {
		return outcome
	}

	// 同候选兼容重试沿用首次响应的首字节时间。
	if pm := step.lifecycle.profiles; pm != nil {
		pm.RecordFirstByte(step.lifecycle.observation.ProfileRequestID)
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

// finishCandidates 汇总所有 URL/Key 耗尽后的最终结果。
func (r *allKeysRunner) finishCandidates() UpstreamAttemptResult {
	if r.failover.lastError == nil {
		err := r.failover.preparationErr
		if err == nil {
			err = errors.New("渠道没有可尝试的密钥")
		}
		return UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral}
	}
	if upstreamcontrol.IsLocalError(r.failover.lastError) {
		// 先让模型和渠道层合并此前的 429，只有纯本地拒绝才由分派层写回 503。
		return UpstreamAttemptResult{LastError: r.failover.lastError, Health: channelHealthNeutral}
	}
	// 容量和限流保持中性。构建失败不覆盖其他候选的实际故障。
	health := channelHealthFailure
	if r.failover.neutralTermination || r.failover.lastFailoverError.isRateLimit() {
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
