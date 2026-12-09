// 本文件定义单次上游尝试的输入契约（UpstreamAttempt + 四个回调类型）与命名结果，
// 让调用方按字段构造/读取，而不依赖长参数列表和位置返回值。
package proxycore

import (
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/metrics"
	"net/http"
	"time"
)

// NextAPIKeyFunc 返回下一个可用 API key（按 failover 策略）
type NextAPIKeyFunc func(upstream *config.UpstreamConfig, failedKeys map[string]bool) (string, error)

// BuildRequestFunc 构建上游请求（upstreamCopy.BaseURL 已写入当前尝试的 BaseURL）
type BuildRequestFunc func(c *ProxyContext, upstreamCopy *config.UpstreamConfig, apiKey string) (*http.Request, error)

// DeprioritizeKeyFunc 对 quota 相关失败的 key 做降级（实现可选择是否记录日志）
type DeprioritizeKeyFunc func(apiKey string)

// HandleSuccessFunc 处理成功响应（负责写回客户端），并返回 usage（可为 nil）。
// resp.Body 的所有权在调用方：回调返回后由上游尝试统一关闭（upstream_attempt_response.go），
// 实现方只消费响应，不要再关一次；需要提前中断读取时按流式取消路径处理。
type HandleSuccessFunc func(c *ProxyContext, resp *http.Response, upstreamCopy *config.UpstreamConfig, apiKey string) (*types.Usage, error)

// UpstreamAttempt 聚合一次上游故障转移所需的依赖、目标和协议回调。
// Context、回调和观测字段属于单次请求生命周期，不应被长期保存。
type UpstreamAttempt struct {
	Context            *ProxyContext
	EnvConfig          *config.EnvConfig
	ConfigManager      *config.ConfigManager
	ChannelScheduler   *scheduler.ChannelScheduler
	Kind               scheduler.ChannelKind
	APIType            string
	MetricsManager     *metrics.MetricsManager
	Upstream           *config.UpstreamConfig
	RequestedModel     string
	AllowModelFailover bool
	URLResults         []urlhealth.Candidate
	RequestBody        []byte
	IsStream           bool
	// RequestTimeoutOverride 是入口按请求指定的超时（如生图）；零表示沿用发送时的全局请求超时。
	RequestTimeoutOverride time.Duration
	NextAPIKey             NextAPIKeyFunc
	BuildRequest           BuildRequestFunc
	DeprioritizeKey        DeprioritizeKeyFunc
	MarkURLFailure         func(url string)
	MarkURLSuccess         func(url string)
	HandleSuccess          HandleSuccessFunc
	LogContext             AttemptLogContext
	// Permit 是本次渠道选择的许可句柄。多渠道分派时由外壳传入，
	// 供发送层的"未发出即失败"路径中性归还探测名额；渠道健康结果记账
	// 仍由外壳在渠道结束时统一执行。单渠道路径为 nil。
	Permit *scheduler.ChannelPermit

	// SkipVisionLayer 用于 compact 控制请求：保留内容安全钩子，不发起视觉辅助调用。
	SkipVisionLayer bool
}

// channelHealthResult 渠道级健康结果。它回答"本次渠道尝试对渠道
// 健康度意味着什么"，与"客户端响应是否已写回"（Handled）和"接下来如何
// 重试"（FailoverError 是否存在）正交，不能由 SuccessKey 是否为空或
// LastError 是否为 nil 推断。
type channelHealthResult = scheduler.ChannelHealthOutcome

const (
	// channelHealthUnset 表示本次没有产生有效尝试或结果未确定（如预检失败、
	// 未选中渠道），调用方不应据此记账；记账属于契约错误。
	channelHealthUnset = scheduler.ChannelHealthUnset
	// channelHealthSuccess 最终成功（含前面有候选失败）。
	channelHealthSuccess = scheduler.ChannelHealthSuccess
	// channelHealthFailure 可重试的真实故障耗尽渠道内候选，或已提交响应后的
	// 真实上游中断。
	channelHealthFailure = scheduler.ChannelHealthFailure
	// channelHealthNeutral 中性结束：内容审核拒绝、客户端取消、容量耗尽、
	// 本地构建/检查错误、不可重试的请求参数错误。不改变渠道健康度。
	channelHealthNeutral = scheduler.ChannelHealthNeutral
)

// UpstreamAttemptResult 是一次上游尝试的命名结果，避免调用方依赖位置返回值。
type UpstreamAttemptResult struct {
	// Attempted 表示已进入渠道内尝试，用于区分未选中渠道与未报告健康结果。
	Attempted bool
	// Handled 表示是否已向客户端写回响应（成功，或不值得故障转移的错误）。
	Handled bool
	// SuccessKey 是成功的 Key；匿名渠道成功时仍为空，以 Health 判定成功。
	SuccessKey string
	// SuccessBaseURLIdx 是成功 BaseURL 的原始索引，用于指标记录。
	SuccessBaseURLIdx int
	// FailoverError 是最后一次可故障转移的上游错误，供多渠道聚合错误使用。
	FailoverError *FailoverError
	// Usage 是本次尝试的用量统计，可能为 nil。
	Usage *types.Usage
	// LastError 是最后一次底层错误，用于日志与上层判断。
	LastError error
	// Health 是本渠道的最终健康结果。渠道级熔断记账只消费该字段，
	// 不得从 SuccessKey / LastError 推断。
	Health channelHealthResult
	// AbortFailover 表示本次失败不允许转入正常调度的下一渠道，外壳应立即按
	// LastError 结束请求（例如映射指定的目标渠道不可用且未启用 Fuzzy 模式）。
	AbortFailover bool
}

func newUpstreamAttemptResult(
	handled bool,
	successKey string,
	successBaseURLIdx int,
	failoverErr *FailoverError,
	usage *types.Usage,
	lastError error,
) UpstreamAttemptResult {
	return UpstreamAttemptResult{
		Handled:           handled,
		SuccessKey:        successKey,
		SuccessBaseURLIdx: successBaseURLIdx,
		FailoverError:     failoverErr,
		Usage:             usage,
		LastError:         lastError,
	}
}

// withHealth 返回带渠道健康结果的副本。
// 各出口在明确本渠道结束原因时调用；未调用时 Health 保持 Unset，即不携带渠道健康结论。
func (r UpstreamAttemptResult) withHealth(h channelHealthResult) UpstreamAttemptResult {
	r.Health = h
	return r
}

// RecordPermitHealth 供独立控制端点按真实健康结论收尾，不从 HTTP/Key 推测。
func (r UpstreamAttemptResult) RecordPermitHealth(permit *scheduler.ChannelPermit) {
	switch r.Health {
	case channelHealthSuccess:
		permit.RecordHealthSuccess()
	case channelHealthFailure:
		permit.RecordHealthFailure()
	default:
		permit.RecordHealthNeutral()
	}
}

// withAbortFailover 返回标记为"不再故障转移"的副本（见 UpstreamAttemptResult.AbortFailover）。
func (r UpstreamAttemptResult) withAbortFailover() UpstreamAttemptResult {
	r.AbortFailover = true
	return r
}

type AttemptLogContext struct {
	ChannelIndex                      int
	Model                             string
	ConversationID                    string
	LogStore                          *metrics.ChannelLogStore
	RequestLogStore                   *metrics.RequestLogStore
	AllowContentPolicyChannelFailover bool
}
