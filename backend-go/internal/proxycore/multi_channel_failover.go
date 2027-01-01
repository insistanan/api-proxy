package proxycore

import (
	"fmt"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"log"
	"time"
)

// TrySelectedChannelFunc 尝试一次选中的渠道，返回该渠道的尝试结果。
type TrySelectedChannelFunc func(selection *scheduler.SelectionResult) UpstreamAttemptResult

// OnMultiChannelHandledFunc 在请求被“处理完成”时回调（成功或非 failover 错误都会触发）。
type OnMultiChannelHandledFunc func(selection *scheduler.SelectionResult, result UpstreamAttemptResult)

// HandleAllFailedFunc 处理“所有渠道都失败”的返回逻辑（不同入口可能有不同错误格式）。
type HandleAllFailedFunc func(c *ProxyContext, failoverErr *FailoverError, lastError error)

// HandleMultiChannelFailover 处理多渠道 failover 外壳逻辑（选渠道 + 聚合错误 + Trace 亲和）。
// 具体“渠道内 Key/BaseURL 轮转”由 trySelectedChannel 实现（通常调用 UpstreamAttempt.TryWithModelMappingFailover）。
//
// 选渠成功后会占用 in-flight 预留：
// - 若该渠道最终 Handled（成功/客户端取消等已写回响应），请求结束后释放预留
// - Fuzzy 模式下若该渠道失败并继续 failover，立即释放预留再选下一个
// 这样并发新对话在选渠瞬间就能看到彼此的占用，避免都打到同一供应商。
func HandleMultiChannelFailover(
	c *ProxyContext,
	envCfg *config.EnvConfig,
	channelScheduler *scheduler.ChannelScheduler,
	kind scheduler.ChannelKind,
	apiType string,
	conversationID string,
	requestedModel string,
	fuzzyMode bool,
	trySelectedChannel TrySelectedChannelFunc,
	onHandled OnMultiChannelHandledFunc,
	handleAllFailed HandleAllFailedFunc,
) {
	if c == nil || envCfg == nil || channelScheduler == nil || trySelectedChannel == nil {
		return
	}
	if handleAllFailed == nil {
		handleAllFailed = func(c *ProxyContext, failoverErr *FailoverError, lastError error) {
			HandleAllChannelsFailed(c, fuzzyMode, failoverErr, lastError, apiType)
		}
	}

	c.startRateLimitRounds()
	defer func() { c.State.rateLimits = nil }()
	rounds := c.State.rateLimits
	failedChannels := make(map[int]bool)
	var lastError error
	var lastFailoverError *FailoverError
	consecutiveTransportFailures := 0
	maxChannelAttempts := channelScheduler.GetActiveChannelCountForModel(kind, requestedModel)
	// 容量不足与其他错误一样，只有开启故障转移才允许更换渠道。

	for channelAttempt := 0; ; channelAttempt++ {
		if channelAttempt >= maxChannelAttempts {
			if !rounds.advance(c) {
				break
			}
			// 只重新开放上一轮确实被限流的源渠道，由调度器重新校验路由和熔断许可。
			for target := range rounds.current {
				delete(failedChannels, target.sourceIndex)
			}
			channelAttempt = 0
		}
		// 检查客户端是否已断开连接
		select {
		case <-c.Request.Context().Done():
			if envCfg.ShouldLog("info") {
				log.Printf("[%s-Cancel] 请求已取消，停止渠道 failover", apiType)
			}
			return
		default:
			// 继续正常流程
		}

		selection, err := channelScheduler.SelectChannel(c.Request.Context(), conversationID, failedChannels, kind, requestedModel)
		if err != nil {
			if lastError == nil {
				lastError = err
			}
			channelAttempt = maxChannelAttempts
			continue
		}

		rounds.sourceIndex = selection.ChannelIndex
		upstream := selection.Upstream
		channelIndex := selection.ChannelIndex
		// 许可限定在本轮，换渠道前归还预留，异常退出也会中性释放探测名额。
		result := func() UpstreamAttemptResult {
			defer selection.Permit.Release()
			if envCfg.ShouldLog("info") && upstream != nil {
				log.Printf("[%s-Select] 选择渠道: [%d] %s (原因: %s, 尝试 %d/%d, inFlight: %d)",
					apiType, channelIndex, upstream.Name, selection.Reason, channelAttempt+1, maxChannelAttempts,
					channelScheduler.GetChannelInFlight(kind, channelIndex))
			}
			result := trySelectedChannel(selection)
			if !result.Handled && isTransportError(result.LastError) {
				consecutiveTransportFailures++
				if consecutiveTransportFailures >= 2 && result.Health == channelHealthFailure {
					// 连续多渠道传输失败可能来自本地网络中断。
					result.Health = channelHealthNeutral
					if envCfg.ShouldLog("info") {
						log.Printf("[%s-Outage] 连续 %d 个渠道发生传输层故障，渠道 [%d] 按中性结果记账", apiType, consecutiveTransportFailures, channelIndex)
					}
				}
			} else {
				consecutiveTransportFailures = 0
			}
			recordChannelHealth(channelScheduler, kind, channelIndex, result.Health, result.Attempted, apiType, selection.Permit)
			return result
		}()
		selection.Permit = nil
		if result.Handled {
			if onHandled != nil {
				onHandled(selection, result)
			}
			// 只有真正成功的请求才设置 Trace 亲和，匿名渠道以显式成功状态识别
			if result.SuccessKey != "" || result.Health == channelHealthSuccess {
				// 设置会话级亲和的条件：新会话；按 trace_affinity 选中（续期）；
				// 或原亲和渠道本次已失败（failover 后建立新亲和）。
				shouldSetAffinity := true
				if affinityMgr := channelScheduler.GetTraceAffinityManager(); affinityMgr != nil {
					oldChannelIdx, hasAffinity := affinityMgr.GetPreferredChannelForKind(string(kind), conversationID)
					shouldSetAffinity = !hasAffinity || selection.Reason == "trace_affinity" || failedChannels[oldChannelIdx]
				}

				if shouldSetAffinity {
					channelScheduler.SetTraceAffinityForKind(kind, conversationID, channelIndex)
				}
				channelScheduler.ConsumePromotionCount(channelIndex, kind)
			}
			return
		}

		failedChannels[channelIndex] = true

		if result.AbortFailover {
			// 显式目标不可用或上游明确拒绝请求时，按本次错误结束。
			log.Printf("[%s-Error] 渠道 [%d] 要求终止渠道故障转移: %v", apiType, channelIndex, result.LastError)
			handleAllFailed(c, result.FailoverError, result.LastError)
			return
		}
		currentError := result.LastError
		if result.FailoverError != nil && currentError == nil {
			if upstream != nil {
				currentError = fmt.Errorf("渠道 [%d] %s 失败", channelIndex, upstream.Name)
			} else {
				currentError = fmt.Errorf("渠道 [%d] 失败", channelIndex)
			}
		}
		lastFailoverError, lastError = mergeFailoverFailure(lastFailoverError, lastError, result.FailoverError, currentError)
		if !fuzzyMode {
			channelAttempt = maxChannelAttempts
			continue
		}

		if result.Attempted && upstream != nil {
			log.Printf("[%s-Failover] 警告: 渠道 [%d] %s 所有密钥都失败，尝试下一个渠道", apiType, channelIndex, upstream.Name)
		}
		if channelAttempt+1 < maxChannelAttempts && rounds.current == nil {
			if !sleepWithContextJitter(c.Request.Context(), 200*time.Millisecond, 300*time.Millisecond) {
				if envCfg.ShouldLog("info") {
					log.Printf("[%s-Cancel] 请求已取消，停止渠道 failover", apiType)
				}
				return
			}
		}
	}

	if c.Request.Context().Err() != nil {
		return
	}
	log.Printf("[%s-Error] 所有渠道都失败了", apiType)
	handleAllFailed(c, lastFailoverError, lastError)
}

// recordChannelHealth 是渠道级熔断记账的唯一出口，
// 经许可句柄带代次记账。Unset 且确有尝试（Attempted）说明调用方
// 没有给出渠道结束结论——跳过记账并记录警告，让契约缺陷可见而不是补成
// 默认成功/失败。
func recordChannelHealth(channelScheduler *scheduler.ChannelScheduler, kind scheduler.ChannelKind, channelIndex int, health channelHealthResult, attempted bool, apiType string, permit *scheduler.ChannelPermit) {
	if permit != nil && health != channelHealthUnset {
		permit.Finish(health)
		return
	}
	switch health {
	case channelHealthSuccess:
		channelScheduler.RecordCircuitSuccess(kind, channelIndex)
	case channelHealthFailure:
		channelScheduler.RecordCircuitFailure(kind, channelIndex)
	case channelHealthNeutral:
		channelScheduler.RecordCircuitNeutral(kind, channelIndex)
	default:
		if attempted {
			log.Printf("[%s-Circuit] 警告: 渠道 [%d] 尝试结束但未携带健康结果，跳过熔断记账", apiType, channelIndex)
		}
	}
}
