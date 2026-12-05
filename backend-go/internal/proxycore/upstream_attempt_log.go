// 本文件是上游尝试的观测侧：把每次尝试写入 ChannelLogStore / RequestLogStore 两份日志
// （含首 token 计时与 codec.MaskAPIKey 脱敏）、向调度器登记对话尝试，
// 以及从 types.Usage 读取各类 token 字段的取值口径。
// 这些函数只做记录与读数，不参与故障转移决策。
package proxycore

import (
	"fmt"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/metrics"
	"math"
	"strings"
	"sync/atomic"
	"time"
)

var attemptLogCounter uint64

var profileRequestCounter uint64

// nextProfileRequestID 生成唯一请求 ID 用于性能画像追踪
func nextProfileRequestID() uint64 {
	return atomic.AddUint64(&profileRequestCounter, 1)
}

func ResetRequestLogFirstToken(c *ProxyContext) {
	if c == nil {
		return
	}
	c.State.firstTokenAt = time.Time{}
}

func MarkRequestLogFirstToken(c *ProxyContext) {
	if c == nil {
		return
	}
	if !c.State.firstTokenAt.IsZero() {
		return
	}
	c.State.firstTokenAt = time.Now()
}

func requestLogFirstTokenMs(c *ProxyContext, start time.Time) int64 {
	if c == nil {
		return 0
	}
	markedAt := c.State.firstTokenAt
	if markedAt.IsZero() || markedAt.Before(start) {
		return 0
	}
	return markedAt.Sub(start).Milliseconds()
}

func recordConversationAttempt(channelScheduler *scheduler.ChannelScheduler, kind scheduler.ChannelKind, upstream *config.UpstreamConfig, logCtx AttemptLogContext, isStream bool) {
	if channelScheduler == nil || strings.TrimSpace(logCtx.ConversationID) == "" || upstream == nil {
		return
	}
	channelScheduler.MarkConversationAttempt(
		logCtx.ConversationID,
		kind,
		logCtx.ChannelIndex,
		upstream.Name,
		logCtx.Model,
		config.ResolveUpstreamModel(logCtx.Model, upstream),
		isStream,
	)
}

func recordAttemptLog(
	c *ProxyContext,
	logCtx AttemptLogContext,
	upstream *config.UpstreamConfig,
	apiType, requestID, baseURL, apiKey, attemptID, status string,
	statusCode int,
	success bool,
	start, finishedAt time.Time,
	errorType, errorMessage string,
	retried, isStream bool,
	usage *types.Usage,
) {
	channelName := ""
	resolvedModel := logCtx.Model
	if upstream != nil {
		channelName = upstream.Name
		resolvedModel = config.ResolveUpstreamModel(logCtx.Model, upstream)
	}
	transform := ""
	if strings.TrimSpace(logCtx.Model) != "" && strings.TrimSpace(resolvedModel) != "" && logCtx.Model != resolvedModel {
		transform = logCtx.Model + " -> " + resolvedModel
	}
	timestamp := finishedAt.Format(time.RFC3339Nano)
	durationMs := time.Since(start).Milliseconds()
	firstTokenMs := requestLogFirstTokenMs(c, start)
	var sent *bool
	var responseHeadersMs *int64
	upstreamStatusCode := 0
	if observation := currentAvailabilityObservation(c); observation != nil {
		value := observation.sent
		sent, responseHeadersMs = &value, observation.responseHeadersMs
		upstreamStatusCode = observation.upstreamStatusCode
	}
	sample := availabilitySample(c, success, statusCode, errorType, errorMessage)
	errorMessage = truncateLogMessage(errorMessage, 500)

	if logCtx.LogStore != nil {
		logCtx.LogStore.Record(&metrics.ChannelLog{
			RequestID:             requestID,
			AttemptID:             attemptID,
			Timestamp:             timestamp,
			Status:                status,
			StatusCode:            statusCode,
			Success:               success,
			DurationMs:            durationMs,
			APIType:               apiType,
			Model:                 logCtx.Model,
			InputTokens:           usageInputTokens(usage),
			OutputTokens:          usageOutputTokens(usage),
			CacheCreationTokens:   usageCacheCreationTokens(usage),
			CacheReadTokens:       usageCacheReadTokens(usage),
			CacheCreation5mTokens: usageCacheCreation5mTokens(usage),
			CacheCreation1hTokens: usageCacheCreation1hTokens(usage),
			ChannelIndex:          logCtx.ChannelIndex,
			ChannelName:           channelName,
			BaseURL:               baseURL,
			KeyMask:               codec.MaskAPIKey(apiKey),
			ErrorType:             errorType,
			ErrorMessage:          errorMessage,
			Retried:               retried,
			Stream:                isStream,
		})
	}
	if logCtx.RequestLogStore != nil {
		logCtx.RequestLogStore.Record(metrics.RequestLogEntry{
			Availability:          sample,
			RequestID:             requestID,
			AttemptID:             attemptID,
			Timestamp:             timestamp,
			APIType:               apiType,
			Status:                status,
			StatusCode:            statusCode,
			Success:               success,
			DurationMs:            durationMs,
			FirstTokenMs:          firstTokenMs,
			StartedAt:             start.UnixMilli(),
			UpstreamSent:          sent,
			ResponseHeadersMs:     responseHeadersMs,
			UpstreamStatusCode:    upstreamStatusCode,
			TPS:                   calculateRequestTPS(usageOutputTokens(usage), durationMs, firstTokenMs, isStream),
			Model:                 logCtx.Model,
			ResolvedModel:         resolvedModel,
			Transform:             transform,
			InputTokens:           usageInputTokens(usage),
			OutputTokens:          usageOutputTokens(usage),
			CacheCreationTokens:   usageCacheCreationTokens(usage),
			CacheReadTokens:       usageCacheReadTokens(usage),
			CacheCreation5mTokens: usageCacheCreation5mTokens(usage),
			CacheCreation1hTokens: usageCacheCreation1hTokens(usage),
			CacheTTL:              usageCacheTTL(usage),
			ChannelIndex:          logCtx.ChannelIndex,
			ChannelName:           channelName,
			BaseURL:               baseURL,
			KeyMask:               codec.MaskAPIKey(apiKey),
			ErrorType:             errorType,
			ErrorMessage:          errorMessage,
			Retried:               retried,
			Stream:                isStream,
			ConversationID:        logCtx.ConversationID,
		})
	}
}

func nextAttemptLogID(prefix string) string {
	seq := atomic.AddUint64(&attemptLogCounter, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), seq)
}

func truncateLogMessage(message string, limit int) string {
	return utils.TruncateRunes(strings.TrimSpace(codec.RedactSensitivePlaceholdersForLog(message)), limit)
}

// proxycoreLogErrorLimit 是响应处理失败日志的回显上限：错误已可能带上游正文，
// 保留首部足够定位，避免单条日志过长。
const proxycoreLogErrorLimit = 2048

const (
	// 上游缓冲后一次性吐出正文时，durationMs - firstTokenMs 极短，除算会产生数万 tok/s 假象。
	minTPSGenerationMs = int64(200)
	maxReasonableTPS   = 2000.0
)

func calculateRequestTPS(outputTokens int, durationMs int64, firstTokenMs int64, isStream bool) float64 {
	if outputTokens <= 0 || durationMs <= 0 {
		return 0
	}
	generationMs := durationMs
	if isStream && firstTokenMs > 0 {
		generationMs = durationMs - firstTokenMs
		if generationMs < minTPSGenerationMs {
			return 0
		}
	} else if !isStream && durationMs < minTPSGenerationMs && outputTokens >= 50 {
		return 0
	}
	if generationMs <= 0 {
		return 0
	}
	tps := float64(outputTokens) / (float64(generationMs) / 1000.0)
	if tps > maxReasonableTPS {
		return 0
	}
	return math.Round(tps*100) / 100
}

func usageInputTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.InputTokens > 0 {
		return usage.InputTokens
	}
	return usage.PromptTokens
}

func usageOutputTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.OutputTokens > 0 {
		return usage.OutputTokens
	}
	return usage.CompletionTokens
}

func usageCacheCreationTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.CacheCreationInputTokens > 0 {
		return usage.CacheCreationInputTokens
	}
	return usage.CacheCreation5mInputTokens + usage.CacheCreation1hInputTokens
}

func usageCacheReadTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	return usage.CacheReadInputTokens
}

func usageCacheCreation5mTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	return usage.CacheCreation5mInputTokens
}

func usageCacheCreation1hTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	return usage.CacheCreation1hInputTokens
}

func usageCacheTTL(usage *types.Usage) string {
	if usage == nil {
		return ""
	}
	return usage.CacheTTL
}
