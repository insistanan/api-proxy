// 本文件实现模型映射"显式目标渠道"分支：把映射命中的（目标模型，目标渠道）交给目标渠道执行。
// 语义为单跳：目标渠道以替换后的单一映射（请求模型 -> 目标模型）执行，不再解析其自身的
// ModelMappingChannels，因此不会形成渠道间递归。目标渠道的在途预留、熔断探测与健康结果
// 归目标渠道所有，在本文件内经目标许可记账；源渠道的健康结论由 upstream_failover.go 决定。
package proxycore

import (
	"fmt"
	"log"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// bindModelTarget 只接收当前尝试持有的可写副本，禁止再次解析目标渠道自身的映射。
func bindModelTarget(up *config.UpstreamConfig, requested, model string) {
	// 空模型只有通配规则能命中，不能将它绑定到空键。
	requested = strings.TrimSpace(requested)
	if requested == "" {
		requested = "*"
	}
	up.DefaultModel = ""
	up.ModelMapping = map[string][]string{requested: {model}}
	up.ModelMappingOrder = nil
	up.ModelMappingChannels = nil
}

// tryMappedChannelTarget 把一个"目标模型 + 显式目标渠道"交给目标渠道执行。
// 返回的 error 仅表示目标渠道在发送前不可用（不存在、禁用、无密钥、熔断、自指等），
// 此时未向上游发送任何请求；调用方据 Fuzzy 模式决定转入下一候选还是直接报错。
// 目标渠道已发送请求后的结果放在 UpstreamAttemptResult 中返回，其 Health 为目标渠道自身的结论，
// 调用方不得把它当作源渠道的健康结果。
func (a UpstreamAttempt) tryMappedChannelTarget(target config.UpstreamModelTarget) (UpstreamAttemptResult, error) {
	if target.ChannelID == a.Upstream.ID {
		return UpstreamAttemptResult{}, fmt.Errorf("映射目标渠道不能是本渠道自身")
	}

	selection, err := a.ChannelScheduler.SelectMappedChannel(a.Kind, target.ChannelID)
	if err != nil {
		return UpstreamAttemptResult{}, err
	}
	permit := selection.Permit
	defer permit.Release()
	targetIdx := selection.ChannelIndex
	targetCopy := selection.Upstream
	if targetCopy.BuiltinProvider != "" || a.Upstream.BuiltinProvider != "" {
		return UpstreamAttemptResult{}, fmt.Errorf("内置免费渠道不支持跨渠道模型映射，请使用 free/ 模型直接请求")
	}

	baseURLs := targetCopy.GetAllBaseURLs()
	if len(baseURLs) == 0 {
		return UpstreamAttemptResult{}, fmt.Errorf("映射目标渠道 %q 没有可用 BaseURL", targetCopy.Name)
	}

	bindModelTarget(targetCopy, a.RequestedModel, target.Model)

	mapped := a
	mapped.Upstream = targetCopy
	mapped.URLResults = a.ChannelScheduler.GetSortedURLsForChannel(a.Kind, targetIdx, baseURLs)
	mapped.LogContext.ChannelIndex = targetIdx

	// 闭包按目标渠道下标重新绑定：密钥降级与 URL 健康必须写到目标渠道，而不是源渠道。
	if a.DeprioritizeKey != nil {
		mapped.DeprioritizeKey = keyDeprioritizer(a.ConfigManager, a.Kind, targetIdx, a.APIType)
	}
	if a.MarkURLFailure != nil {
		mapped.MarkURLFailure = func(url string) {
			a.ChannelScheduler.MarkURLFailure(a.Kind, targetIdx, url)
		}
	}
	if a.MarkURLSuccess != nil {
		mapped.MarkURLSuccess = func(url string) {
			a.ChannelScheduler.MarkURLSuccess(a.Kind, targetIdx, url)
		}
	}

	log.Printf("[%s-ModelMapping] 模型 %s 指定目标渠道 [%d] %s，目标模型 %s",
		a.APIType, a.RequestedModel, targetIdx, targetCopy.Name, target.Model)

	result := mapped.tryWithAllKeys()
	// 目标渠道的健康结论只提交给目标许可。
	recordChannelHealth(a.ChannelScheduler, a.Kind, targetIdx, result.Health, result.Attempted, a.APIType, permit)
	return result, nil
}
