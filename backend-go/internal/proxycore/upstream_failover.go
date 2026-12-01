// 本文件是单渠道内"模型映射层"故障转移的入口：把请求模型解析成候选上游模型序列
// （多候选按 modelMapping 的显式数组顺序，AllowModelFailover 为假时只保留首个），逐个交给
// Key/BaseURL 层循环（upstream_attempt_keys.go）尝试。
// 附带 BaseURL 候选列表的构造（BuildDefaultURLResults）与对话粘性偏好
// （preferConversationBaseURL）。
package proxycore

import (
	"context"
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/dialogue/routing/intent"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/types"
)

// TryWithModelMappingFailover 按模型映射执行上游故障转移。
func (a UpstreamAttempt) TryWithModelMappingFailover() UpstreamAttemptResult {
	preparedCompaction, err := a.prepareCompactionAttempt()
	if err != nil {
		a.Context.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "COMPACTION_INCOMPATIBLE"})
		return newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral).withAbortFailover()
	}
	a = preparedCompaction
	if a.Context != nil && a.Context.Request != nil {
		a.Context.Request = a.Context.Request.WithContext(upstreamcontrol.WithScope(a.Context.Request.Context()))
	}
	if a.isFreeAttempt() {
		prepared, err := a.prepareFreeModels()
		if err != nil {
			a.Context.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error(), "code": "FREE_MODELS_UNAVAILABLE"})
			return newUpstreamAttemptResult(true, "", 0, nil, nil, err).withHealth(channelHealthNeutral)
		}
		a = prepared
	}
	return a.tryWithModelMappingFailover()
}

// tryWithModelMappingFailover 在模型映射级别进行 failover。
// 每个候选是（目标模型，可选的显式目标渠道）：未指定渠道的候选留在本渠道内执行；
// 指定了渠道的候选交给目标渠道单跳执行（见 upstream_attempt_mapped.go）。
// 非 Fuzzy 模式下仅尝试首个映射候选，避免跨模型故障转移。
func (a UpstreamAttempt) tryWithModelMappingFailover() UpstreamAttemptResult {
	// 目标模型与目标渠道来自同一条映射规则，保证二者始终对应
	targetModels, targetChannelIDs := config.ResolveUpstreamModelTargets(a.RequestedModel, a.Upstream)
	if turn := intent.TurnFrom(a.Context.Request.Context()); turn != nil && a.Upstream != nil && compactionRequest(a.Context).Kind != "native" {
		previous := turn.PinnedModel(a.Upstream.ID)
		found := false
		for i, target := range targetModels {
			if previous != "" && target == previous && targetChannelIDs[i] == "" {
				targetModels = append([]string(nil), targetModels...)
				targetChannelIDs = append([]string(nil), targetChannelIDs...)
				copy(targetModels[1:i+1], targetModels[:i])
				copy(targetChannelIDs[1:i+1], targetChannelIDs[:i])
				targetModels[0], targetChannelIDs[0] = previous, ""
				found = true
				break
			}
		}
		// 上轮可能由其他渠道的模型映射转入本渠道，实际模型不一定出现在本渠道映射中。
		if previous != "" && !found && !a.isFreeAttempt() {
			targetModels = append([]string{previous}, targetModels...)
			targetChannelIDs = append([]string{""}, targetChannelIDs...)
		}
	}

	if len(targetModels) == 0 {
		// 没有映射，直接使用原始模型
		targetModels = []string{a.RequestedModel}
		targetChannelIDs = []string{""}
	}
	if !a.AllowModelFailover && len(targetModels) > 1 {
		targetModels = targetModels[:1]
		targetChannelIDs = targetChannelIDs[:1]
	}

	// 只有一个本地目标：直接执行单目标路径
	if len(targetModels) == 1 && targetChannelIDs[0] == "" {
		if intent.TurnFrom(a.Context.Request.Context()) != nil {
			a.Upstream = a.Upstream.Clone()
			a.Upstream.DefaultModel = targetModels[0]
			a.Upstream.ModelMapping = nil
			a.Upstream.ModelMappingChannels = nil
		}
		return a.tryWithAllKeys()
	}

	// 多个候选，或单个显式目标渠道：依次尝试
	log.Printf("[%s-ModelMapping] 模型 %s 映射到 %d 个备选: %v", a.APIType, a.RequestedModel, len(targetModels), targetModels)

	var lastFailoverError *FailoverError
	var lastErr error
	// 只有本渠道真实失败才影响源健康；本地协议不支持不属于上游故障。
	mappedRouted := false
	unsupportedTargets := make(map[string]bool)
	localFailure := false
	retryDeadline := time.Now().Add(freeModelRetryWindow)

	for modelIdx, targetModel := range targetModels {
		// 不截断已建立的响应；重试窗口到期后不再开启新模型尝试。
		if a.isFreeAttempt() && modelIdx > 0 && time.Now().After(retryDeadline) {
			if lastErr != nil {
				lastErr = fmt.Errorf("免费模型重试窗口已耗尽: %w", lastErr)
			} else {
				lastErr = fmt.Errorf("免费模型重试窗口已耗尽")
			}
			break
		}
		channelID := targetChannelIDs[modelIdx]
		if unsupportedTargets[channelID] {
			continue
		}

		// 检查客户端是否已取消
		select {
		case <-a.Context.Request.Context().Done():
			log.Printf("[%s-Cancel] 客户端已取消，停止模型 failover", a.APIType)
			// 客户端明确取消：中性结束，立即停止。
			return newUpstreamAttemptResult(true, "", 0, nil, nil, context.Canceled).withHealth(channelHealthNeutral)
		default:
		}

		var result UpstreamAttemptResult
		if channelID == "" {
			log.Printf("[%s-ModelMapping] 尝试备选模型 %d/%d: %s -> %s",
				a.APIType, modelIdx+1, len(targetModels), a.RequestedModel, targetModel)

			// 创建上游副本，临时覆盖模型映射为当前尝试的单一模型。
			// 渠道登记同样清空：本地候选不再解析映射登记（单跳）。
			upstreamCopy := a.Upstream.Clone()
			upstreamCopy.DefaultModel = ""
			upstreamCopy.ModelMapping = map[string][]string{
				a.RequestedModel: {targetModel},
			}
			// 顺序属于原映射整体，覆盖映射后必须清空，否则旧顺序会让目标模型解析失效。
			upstreamCopy.ModelMappingOrder = nil
			upstreamCopy.ModelMappingChannels = nil

			modelAttempt := a
			modelAttempt.Upstream = upstreamCopy
			result = modelAttempt.tryWithAllKeys()
			if result.Handled {
				if result.SuccessKey != "" || result.Health == channelHealthSuccess {
					log.Printf("[%s-ModelMapping] 模型 %s (备选 %d/%d) 请求成功",
						a.APIType, targetModel, modelIdx+1, len(targetModels))
				}
				// handled=true：成功，或非 failover 错误（如客户端取消、参数错误等）
				return result
			}
		} else {
			mappedRouted = true
			mappedResult, err := a.tryMappedChannelTarget(targetModel, channelID)
			if err != nil {
				lastFailoverError, lastErr = mergeFailoverFailure(lastFailoverError, lastErr, nil, err)
				log.Printf("[%s-ModelMapping] 映射目标渠道不可用，模型 %s -> %s: %v",
					a.APIType, a.RequestedModel, targetModel, err)
				if !a.ConfigManager.GetFuzzyModeEnabledForProtocol(string(a.Kind)) {
					// 非 Fuzzy：目标渠道不可用直接报错，不转入正常调度的下一渠道
					return newUpstreamAttemptResult(false, "", 0, nil, nil, err).
						withHealth(mappingSourceHealth(localFailure, mappedRouted)).
						withAbortFailover()
				}
				// Fuzzy：继续下一个候选，全部耗尽后由外层转入正常调度的下一渠道
				continue
			}
			result = mappedResult
			if result.Handled {
				// 目标渠道已写回响应：源渠道健康结论由映射路径决定，目标渠道已自行记账
				return result.withHealth(mappingSourceHealth(localFailure, mappedRouted))
			}
		}

		// 本地容量不足必须穿透模型层，避免换模型后再次等待同一组合。
		if isLocalAdmissionError(result.LastError) || result.AbortFailover {
			if channelID != "" && !a.ConfigManager.GetFuzzyModeEnabledForProtocol(string(a.Kind)) {
				return result.withHealth(channelHealthNeutral).withAbortFailover()
			}
			return result.withHealth(channelHealthNeutral)
		}
		if types.IsUnsupportedProtocol(result.LastError) {
			// 同一渠道的其他模型仍使用同一转换协议；显式的其他渠道可继续。
			unsupportedTargets[channelID] = true
		} else if channelID == "" && result.Health == channelHealthFailure {
			localFailure = true
		}
		// 未处理（failover 错误），保存错误信息并尝试下一个候选
		lastFailoverError, lastErr = mergeFailoverFailure(lastFailoverError, lastErr, result.FailoverError, result.LastError)

		log.Printf("[%s-ModelMapping] 模型 %s (备选 %d/%d) 失败，尝试下一个备选模型",
			a.APIType, targetModel, modelIdx+1, len(targetModels))
	}

	// 所有候选都失败
	log.Printf("[%s-ModelMapping] 所有 %d 个备选模型都失败", a.APIType, len(targetModels))
	if !localFailure && len(unsupportedTargets) > 0 {
		return newUpstreamAttemptResult(false, "", 0, lastFailoverError, nil, lastErr).
			withHealth(channelHealthNeutral)
	}
	// 可重试故障耗尽全部候选：源渠道的健康结论按参与方式决定。
	return newUpstreamAttemptResult(false, "", 0, lastFailoverError, nil, lastErr).
		withHealth(mappingSourceHealth(localFailure, mappedRouted))
}

func preferConversationBaseURL(
	channelScheduler *scheduler.ChannelScheduler,
	envCfg *config.EnvConfig,
	apiType string,
	logCtx AttemptLogContext,
	urlResults []urlhealth.Candidate,
) []urlhealth.Candidate {
	if channelScheduler == nil || logCtx.ConversationID == "" {
		return urlResults
	}
	preferredBaseURL, ok := channelScheduler.GetPreferredBaseURL(logCtx.ConversationID)
	if !ok {
		return urlResults
	}
	if envCfg != nil && envCfg.ShouldLog("info") {
		log.Printf("[%s-BaseURL-Affinity] conversation sticky prefer %s", apiType, upstreamreq.RedactURL(preferredBaseURL))
	}
	return scheduler.PreferBaseURLInResults(urlResults, preferredBaseURL)
}

// BuildDefaultURLResults 将 URLs 转为按原始顺序的结果列表（无动态排序）
func BuildDefaultURLResults(urls []string) []urlhealth.Candidate {
	return urlhealth.InConfigOrder(urls)
}
