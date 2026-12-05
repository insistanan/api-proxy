package proxycore

import (
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"log"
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
	capacitySkipped ...int,
) {
	if c == nil || envCfg == nil || channelScheduler == nil || trySelectedChannel == nil {
		return
	}
	if handleAllFailed == nil {
		handleAllFailed = func(c *ProxyContext, failoverErr *FailoverError, lastError error) {
			HandleAllChannelsFailed(c, false, failoverErr, lastError, apiType)
		}
	}

	failedChannels := make(map[int]bool)
	var lastError error
	var lastFailoverError *FailoverError
	for _, index := range capacitySkipped {
		failedChannels[index] = true
		lastError = scheduler.ErrBranchCapacity
	}

	maxChannelAttempts := channelScheduler.GetActiveChannelCountForModel(kind, requestedModel) - len(failedChannels)
	// 容量不足是选渠跳过条件；只有 fuzzy 模式允许真实失败后的跨渠道重试。

	for channelAttempt := 0; channelAttempt < maxChannelAttempts; channelAttempt++ {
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
			break
		}

		upstream := selection.Upstream
		channelIndex := selection.ChannelIndex
		// releaseAttempt 结束本次渠道尝试：释放 in-flight 预留，按显式 Health 记熔断账
		// （探测名额随记账释放），最后释放许可句柄。
		// 注意：上游实际 ActiveRequests 仍由 ProfileManager 独立维护。
		releaseAttempt := func(result UpstreamAttemptResult) {
			if selection.Permit != nil {
				selection.Permit.ReleaseReservation()
			}
			recordChannelHealth(channelScheduler, kind, channelIndex, result.Health, result.Attempted, apiType, selection.Permit)
			if selection.Permit != nil {
				selection.Permit.Release()
				selection.Permit = nil
			}
		}

		if envCfg.ShouldLog("info") && upstream != nil {
			log.Printf("[%s-Select] 选择渠道: [%d] %s (原因: %s, 尝试 %d/%d, inFlight: %d)",
				apiType, channelIndex, upstream.Name, selection.Reason, channelAttempt+1, maxChannelAttempts,
				channelScheduler.GetChannelInFlight(kind, channelIndex))
		}

		result := trySelectedChannel(selection)
		if result.Handled {
			// 请求已完成（成功或已写回非 failover 错误）。熔断记账只消费显式 Health，
			// 不从 SuccessKey / LastError 推断；Unset 视为契约缺陷，跳过记账并可见。
			releaseAttempt(result)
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

		// 当前渠道失败，先结束本次尝试再选下一渠道，避免失败渠道继续占负载。
		releaseAttempt(result)
		failedChannels[channelIndex] = true

		if result.AbortFailover {
			// 显式映射目标不可用且未启用 Fuzzy：不转入下一渠道，直接按该错误结束。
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
		if !fuzzyMode && !errors.Is(currentError, scheduler.ErrBranchCapacity) {
			break
		}

		if result.Attempted && upstream != nil {
			log.Printf("[%s-Failover] 警告: 渠道 [%d] %s 所有密钥都失败，尝试下一个渠道", apiType, channelIndex, upstream.Name)
		}
	}

	log.Printf("[%s-Error] 所有渠道都失败了", apiType)
	handleAllFailed(c, lastFailoverError, lastError)
}

// recordChannelHealth 是渠道级熔断记账的唯一出口，
// 经许可句柄带代次记账。Unset 且确有尝试（Attempted）说明调用方
// 没有给出渠道结束结论——跳过记账并记录警告，让契约缺陷可见而不是补成
// 默认成功/失败。
func recordChannelHealth(channelScheduler *scheduler.ChannelScheduler, kind scheduler.ChannelKind, channelIndex int, health channelHealthResult, attempted bool, apiType string, permit *scheduler.ChannelPermit) {
	var outcome func()
	if permit != nil {
		switch health {
		case channelHealthSuccess:
			outcome = permit.RecordHealthSuccess
		case channelHealthFailure:
			outcome = permit.RecordHealthFailure
		case channelHealthNeutral:
			outcome = permit.RecordHealthNeutral
		}
	}
	if outcome != nil {
		outcome()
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
