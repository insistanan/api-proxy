package llmgate

import (
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/metrics"
)

func (c *Caller) recordFinalizeFailure(baseURL, apiKey string, selection *SelectedChannel, metricsRequestID uint64) {
	c.ChannelScheduler.RecordRequestFinalizeFailure(baseURL, apiKey, selection.ChannelIndex, metricsRequestID, selection.Kind)
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
}

func (c *Caller) recordFinalizeNeutral(baseURL, apiKey string, selection *SelectedChannel, metricsRequestID uint64) {
	if manager := c.ChannelScheduler.MetricsManager(selection.Kind); manager != nil {
		manager.RecordRequestFinalizeNeutral(baseURL, apiKey, selection.ChannelIndex, metricsRequestID)
	}
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
}

func (c *Caller) recordAttempt(
	selection *SelectedChannel,
	upstream *config.UpstreamConfig,
	trace *callLogContext,
	attemptID, model, baseURL, apiKey, status string,
	statusCode int,
	success bool,
	startedAt time.Time,
	errorType, errorMessage string,
	retried bool,
	usage *types.Usage,
) {
	if c.ChannelScheduler == nil || selection == nil || upstream == nil {
		return
	}
	trace.recorded = true
	tokens, err := tokenusage.AttemptNumbers(usage)
	if err != nil {
		log.Printf("[LLMGate-Usage] requestId=%s 用量数据异常: %v", trace.RequestID, err)
	}
	entry := metrics.ChannelLog{
		AttemptLog: metrics.AttemptLog{
			RequestID:           trace.RequestID,
			AttemptID:           attemptID,
			Timestamp:           time.Now().Format(time.RFC3339Nano),
			Status:              status,
			StatusCode:          statusCode,
			Success:             success,
			DurationMs:          time.Since(startedAt).Milliseconds(),
			APIType:             trace.APIType,
			Model:               model,
			InputTokens:         int(tokens.Input),
			InputTotalTokens:    tokens.InputTotal,
			OutputTokens:        usageOutputTokens(usage),
			CacheCreationTokens: int(tokens.CacheCreation),
			CacheReadTokens:     int(tokens.CacheRead),
			ChannelIndex:        selection.ChannelIndex,
			ChannelName:         upstream.Name,
			ErrorType:           errorType,
			ErrorMessage:        truncateBody([]byte(redactCallText(errorMessage, apiKey))),
			Retried:             retried,
			Stream:              trace.stream,
		},
		BaseURL: baseURL,
		KeyMask: codec.MaskAPIKey(apiKey),
	}
	if store := c.ChannelScheduler.GetChannelLogStore(selection.Kind); store != nil {
		store.Record(&entry)
	}
	if store := c.RequestLogStore; store != nil {
		var sample *availability.Sample
		sent := trace.sent
		if sent && upstream.ID != "" && model != "" {
			identityUpstream := upstream.Clone()
			identityUpstream.BaseURL = baseURL
			outcome, reason := availability.Classify(success, statusCode, errorType, errorMessage)
			sample = &availability.Sample{Kind: string(selection.Kind), ChannelID: upstream.ID, Model: model,
				CandidateID: identityUpstream.RequestIdentity(apiKey).Fingerprint(), Outcome: outcome, Reason: reason}
		}
		upstreamStatus := 0
		if sent {
			upstreamStatus = statusCode
		}
		store.Record(metrics.RequestLogEntry{
			UpstreamSent:       &sent,
			UpstreamStatusCode: upstreamStatus,
			Availability:       sample,
			AttemptLog:         entry.AttemptLog,
			FirstTokenMs:       trace.firstTokenMs,
			ResolvedModel:      entry.Model,
			BaseURL:            entry.BaseURL,
			KeyMask:            entry.KeyMask,
			ConversationID:     trace.ConversationID,
			ParentRequestID:    trace.ParentRequestID,
		})
	}
}

func usageOutputTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	return usage.OutputTokens
}

func truncateBody(body []byte) string {
	return utils.TruncateRunes(string(body), 512)
}

func redactCallText(text, apiKey string) string {
	if apiKey != "" {
		text = strings.ReplaceAll(text, apiKey, codec.MaskAPIKey(apiKey))
	}
	return sensitive.RedactAuditText(codec.RedactSensitivePlaceholdersForLog(text))
}
