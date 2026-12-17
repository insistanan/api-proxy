// 本文件是单渠道内"模型映射层"故障转移的入口：把请求模型解析成候选上游模型序列
// （多候选按 modelMapping 的显式数组顺序，AllowModelFailover 为假时只保留首个），逐个交给
// Key/BaseURL 层循环（upstream_attempt_keys.go）尝试。
// 附带 BaseURL 候选列表的构造（BuildDefaultURLResults）与对话粘性偏好
// （preferConversationBaseURL）。
package proxycore

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/types"
)

// TryWithModelMappingFailover 按模型映射执行上游故障转移。
func (a UpstreamAttempt) TryWithModelMappingFailover() UpstreamAttemptResult {
	if a.Context != nil && a.Context.Request != nil {
		if err := a.Context.Request.Context().Err(); err != nil {
			return handledNeutral(err)
		}
	}
	if err := a.validateDependencies(); err != nil {
		return UpstreamAttemptResult{LastError: err, Health: channelHealthNeutral, AbortFailover: true}
	}
	preparedCompaction, err := a.prepareCompactionAttempt()
	if err != nil {
		a.Context.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "COMPACTION_INCOMPATIBLE"})
		return handledNeutral(err).withAbortFailover()
	}
	a = preparedCompaction
	a.Context.Request = a.Context.Request.WithContext(upstreamcontrol.WithScope(a.Context.Request.Context()))
	if a.isFreeAttempt() {
		prepared, err := a.prepareFreeModels()
		if err != nil {
			a.Context.JSON(http.StatusServiceUnavailable, map[string]any{"error": err.Error(), "code": "FREE_MODELS_UNAVAILABLE"})
			return handledNeutral(err)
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
	targets := config.ResolveUpstreamModelTargets(a.RequestedModel, a.Upstream)
	if !a.AllowModelFailover && len(targets) > 1 {
		targets = targets[:1]
	}
	// 无映射或只有一个本地目标时沿用原有构建器的模型解析。
	if len(targets) == 0 || len(targets) == 1 && targets[0].ChannelID == "" {
		return a.tryWithAllKeys()
	}

	// 多个候选，或单个显式目标渠道：依次尝试
	log.Printf("[%s-ModelMapping] 模型 %s 映射到 %d 个备选: %v", a.APIType, a.RequestedModel, len(targets), targets)

	var lastFailoverError *FailoverError
	var lastErr error
	// 只有本渠道真实失败才影响源健康；本地协议不支持不属于上游故障。
	unsupportedTargets := make(map[string]bool)
	sourceHealth := channelHealthNeutral
	attempted := false
	retryDeadline := time.Now().Add(freeModelRetryWindow)

	for modelIdx, target := range targets {
		// 不截断已建立的响应；重试窗口到期后不再开启新模型尝试。
		if a.isFreeAttempt() && modelIdx > 0 && time.Now().After(retryDeadline) {
			if lastErr != nil {
				lastErr = fmt.Errorf("免费模型重试窗口已耗尽: %w", lastErr)
			} else {
				lastErr = fmt.Errorf("免费模型重试窗口已耗尽")
			}
			break
		}
		targetModel, channelID := target.Model, target.ChannelID
		if unsupportedTargets[channelID] {
			continue
		}

		if err := a.Context.Request.Context().Err(); err != nil {
			return UpstreamAttemptResult{Handled: true, Attempted: attempted, LastError: err, Health: sourceHealth}
		}

		var result UpstreamAttemptResult
		if channelID == "" {
			modelAttempt := a
			modelAttempt.Upstream = a.Upstream.Clone()
			bindModelTarget(modelAttempt.Upstream, a.RequestedModel, targetModel)
			result = modelAttempt.tryWithAllKeys()
			if result.Health == channelHealthFailure {
				sourceHealth = channelHealthFailure
			}
		} else {
			mapped, err := a.tryMappedChannelTarget(target)
			if err != nil {
				log.Printf("[%s-ModelMapping] 映射目标渠道不可用，模型 %s -> %s: %v", a.APIType, a.RequestedModel, targetModel, err)
				if !a.AllowModelFailover {
					return UpstreamAttemptResult{LastError: err, Health: sourceHealth, AbortFailover: true, Attempted: attempted}
				}
				lastFailoverError, lastErr = mergeFailoverFailure(lastFailoverError, lastErr, nil, err)
				continue
			}
			// 目标许可已经记账，外壳只接收源渠道自身的健康结果。
			result = mapped.withHealth(sourceHealth)
		}
		attempted = attempted || result.Attempted
		result.Attempted = attempted
		if result.Handled {
			return result
		}
		// 容量不足不能换模型后再次等待同一组合。
		if isLocalAdmissionError(result.LastError) || result.AbortFailover {
			if isLocalCooldown(result.LastError) {
				result.FailoverError, result.LastError = mergeFailoverFailure(lastFailoverError, lastErr, result.FailoverError, result.LastError)
			}
			if channelID != "" && !a.AllowModelFailover {
				return result.withAbortFailover()
			}
			return result
		}
		if types.IsUnsupportedProtocol(result.LastError) {
			unsupportedTargets[channelID] = true
		}
		// 未处理（failover 错误），保存错误信息并尝试下一个候选
		lastFailoverError, lastErr = mergeFailoverFailure(lastFailoverError, lastErr, result.FailoverError, result.LastError)

		log.Printf("[%s-ModelMapping] 模型 %s (备选 %d/%d) 失败，尝试下一个备选模型",
			a.APIType, targetModel, modelIdx+1, len(targets))
	}

	// 所有候选都失败
	log.Printf("[%s-ModelMapping] 所有 %d 个备选模型都失败", a.APIType, len(targets))
	return UpstreamAttemptResult{Attempted: attempted, FailoverError: lastFailoverError, LastError: lastErr, Health: sourceHealth}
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
