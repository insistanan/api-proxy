// 本文件是上游尝试的观测侧：把每次尝试写入 ChannelLogStore / RequestLogStore 两份日志
// （含首 token 计时与 codec.MaskAPIKey 脱敏）、向会话注册表登记对话尝试，
// 以及从 types.Usage 读取各类 token 字段的取值口径。
// 这些函数只做记录与读数，不参与故障转移决策。
package proxycore

import (
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/metrics"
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

func recordConversationAttempt(registry *conversation.Registry, kind scheduler.ChannelKind, upstream *config.UpstreamConfig, logCtx AttemptLogContext, isStream bool) {
	if registry == nil || strings.TrimSpace(logCtx.ConversationID) == "" || upstream == nil {
		return
	}
	registry.MarkAttempt(
		logCtx.ConversationID,
		string(kind),
		logCtx.ChannelIndex,
		upstream.Name,
		logCtx.Model,
		config.ResolveUpstreamModel(logCtx.Model, upstream),
		isStream,
	)
}

func (a UpstreamAttempt) recordAttemptLog(
	requestID, baseURL, apiKey, attemptID string,
	start, finishedAt time.Time,
	result attemptResult,
	tokens tokenusage.AttemptTokens,
) {
	c, logCtx, upstream := a.Context, a.LogContext, a.Upstream
	success := result.status == attemptCompleted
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
	var thinkingRepair string
	observation := currentAvailabilityObservation(c)
	if observation != nil {
		thinkingRepair = observation.thinkingRepair
		value := observation.sent
		sent, responseHeadersMs = &value, observation.responseHeadersMs
		upstreamStatusCode = observation.upstreamStatusCode
	}
	sample := availabilitySample(c, success, result.statusCode, result.errorType, result.errorMessage)
	errorMessage := truncateLogMessage(result.errorMessage, 500)
	keyMask := codec.MaskAPIKey(apiKey)
	output := tokenusage.OutputTokens(result.usage)
	var cache5m, cache1h int
	var ttl string
	if usage := result.usage; usage != nil {
		cache5m, cache1h = usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens
		ttl = usage.CacheTTL
	}

	attempt := metrics.AttemptLog{
		RequestID:             requestID,
		AttemptID:             attemptID,
		Timestamp:             timestamp,
		Status:                string(result.status),
		StatusCode:            result.statusCode,
		Success:               success,
		DurationMs:            durationMs,
		APIType:               a.APIType,
		Model:                 logCtx.Model,
		InputTokens:           int(tokens.Input),
		InputTotalTokens:      tokens.InputTotal,
		OutputTokens:          output,
		CacheCreationTokens:   int(tokens.CacheCreation),
		CacheReadTokens:       int(tokens.CacheRead),
		CacheCreation5mTokens: cache5m,
		CacheCreation1hTokens: cache1h,
		ChannelIndex:          logCtx.ChannelIndex,
		ChannelName:           channelName,
		ErrorType:             result.errorType,
		ErrorMessage:          errorMessage,
		Retried:               result.retried,
		Stream:                a.IsStream,
	}
	if logCtx.LogStore != nil {
		logCtx.LogStore.Record(&metrics.ChannelLog{AttemptLog: attempt, BaseURL: baseURL, KeyMask: keyMask})
	}
	if logCtx.RequestLogStore != nil {
		entry := metrics.RequestLogEntry{
			AttemptLog:         attempt,
			ThinkingRepair:     thinkingRepair,
			Availability:       sample,
			FirstTokenMs:       firstTokenMs,
			StartedAt:          start.UnixMilli(),
			UpstreamSent:       sent,
			ResponseHeadersMs:  responseHeadersMs,
			UpstreamStatusCode: upstreamStatusCode,
			TPS:                calculateRequestTPS(output, durationMs, firstTokenMs, a.IsStream),
			ResolvedModel:      resolvedModel,
			Transform:          transform,
			CacheTTL:           ttl,
			BaseURL:            baseURL,
			KeyMask:            keyMask,
			ConversationID:     logCtx.ConversationID,
		}
		if observation != nil {
			entry.SentUpstreamModel, entry.UpstreamResponseModel, entry.UpstreamResponseModelConflict = observation.modelsForLog()
		}
		logCtx.RequestLogStore.Record(entry)
	}
}

func nextAttemptLogID(prefix string) string {
	seq := atomic.AddUint64(&attemptLogCounter, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), seq)
}

func truncateLogMessage(message string, limit int) string {
	return utils.TruncateRunes(strings.TrimSpace(codec.RedactSensitivePlaceholdersForLog(message)), limit)
}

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
