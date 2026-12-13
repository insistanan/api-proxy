package responses

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
)

func (r *responsesStreamRun) startStream() {
	if r.streamStarted {
		return
	}
	upstreamreq.ForwardResponseHeaders(r.in.Resp.Header, r.in.GinCtx.Writer)
	common.SetSSEHeaders(r.in.GinCtx)
	r.in.GinCtx.Status(r.in.Resp.StatusCode)
	r.streamStarted = true
}

func (r *responsesStreamRun) writeEvent(event string, terminal bool) bool {
	if r.clientGone {
		return false
	}
	if err := r.in.GinCtx.Request.Context().Err(); err != nil {
		r.clientGone = true
		r.streamWriteErr = err
		return false
	}
	r.startStream()
	common.MarkRequestLogFirstToken(r.in.GinCtx)
	if err := common.WriteStreamString(r.in.GinCtx.Writer, r.flusher, event); err != nil {
		r.clientGone = true
		r.streamWriteErr = err
		if !isClientDisconnectError(err) {
			log.Printf("[Responses-Stream] 警告: 流式响应传输错误: %v", err)
		}
		return false
	}
	if !terminal {
		r.sessionCollector.consumeEvent(event)
	}
	return true
}

func (r *responsesStreamRun) flushBufferedEvents() {
	for _, buffered := range r.bufferedEvents {
		if !r.writeEvent(buffered, isResponsesTerminalType(responsesEventType(buffered))) {
			break
		}
	}
	r.bufferedEvents = nil
	r.bufferedBytes = 0
}

func (r *responsesStreamRun) commitStream(delivered bool) error {
	if r.in.OriginalReq == nil || r.committed {
		return nil
	}
	if err := r.sessionCollector.Err(); err != nil {
		return &sessionCommitError{Err: err}
	}
	sessionTokens := r.upstreamUsage.TotalTokens
	if sessionTokens <= 0 {
		sessionTokens = r.upstreamUsage.InputTokens + r.upstreamUsage.OutputTokens
	}
	if !r.hasUsage {
		sessionTokens = r.collectedUsage.TotalTokens
	}
	outputItems := r.sessionCollector.Items()
	if err := r.sessionCollector.Err(); err != nil {
		return &sessionCommitError{Err: err}
	}
	if delivered {
		hasTool := false
		for _, item := range outputItems {
			if item.Type == "function_call" || item.Type == "custom_tool_call" {
				hasTool = true
			}
		}
		if !hasTool {
			return &sessionCommitError{Err: fmt.Errorf("已交付工具前仍有未完成条目，无法提交完整历史前缀")}
		}
	}
	if err := commitResponsesTurn(r.in.GinCtx, r.in.SessionManager, r.in.OriginalReq,
		outputItems, sessionTokens, r.streamResponseID, responseUpstreamOwner(r.in.Resp), false, delivered); err != nil {
		return err
	}
	r.committed = true
	return nil
}

// attachUsageFallback 在失败时保留上游已上报的 usage，并合并上游原始行里的输入总量。
func (r *responsesStreamRun) attachUsageFallback(usage **types.Usage, resultErr *error) {
	if *resultErr != nil && r.hasUsage {
		*usage = r.upstreamUsage.snapshot(false)
	}
	if r.reportedUsage == nil {
		return
	}
	if *usage == nil || !r.hasUsage {
		*usage = r.reportedUsage
	} else {
		(*usage).UnattributedCacheInput = r.reportedUsage.UnattributedCacheInput
		(*usage).InputTotalTokens = r.reportedUsage.InputTotalTokens
	}
}

// finalize 处理流结束后的取消判定、补发、日志与用量返回。
func (r *responsesStreamRun) finalize() (*types.Usage, error) {
	contextErr := r.in.GinCtx.Request.Context().Err()
	toolCallCompletedCancellation := r.toolCallDelivered && errors.Is(contextErr, context.Canceled)
	// 已成功写出终止事件后，客户端关闭 SSE 属于正常收尾；仍未交付的
	// 流以及写出失败继续按取消或传输错误处理，不能仅凭 HTTP 200 判成功。
	if contextErr != nil && !r.streamCompleted && !toolCallCompletedCancellation {
		return nil, contextErr
	}
	if r.streamWriteErr != nil && !toolCallCompletedCancellation {
		return nil, r.streamWriteErr
	}
	if toolCallCompletedCancellation && r.envCfg.ShouldLog("info") {
		log.Printf("[Responses-Stream] 工具调用已完整交付，客户端结束当前流，按成功回合记录")
	}

	// 流正常结束但没有内容时才按瞬时空响应重试；不要覆盖转换或读取错误。
	if r.buffering && !r.in.GinCtx.Writer.Written() && (r.streamReadErr == nil || errors.Is(r.streamReadErr, io.EOF)) {
		log.Printf("[Responses-Stream] 流结束仍无内容，判定为空响应 (buffered=%d)", len(r.bufferedEvents))
		return nil, proxycore.NewRetrySameCandidateError(ErrEmptyStreamResponse)
	}
	if !r.streamCompleted && !toolCallCompletedCancellation {
		if err := codec.CheckStreamCompletion(r.in.GinCtx.Request.Context(), r.streamCompleted, r.streamReadErr); err != nil {
			return nil, err
		}
	}
	remaining, err := pipeline.DrainAttachedStreamRestoration(common.SafetyContext(r.in.GinCtx))
	if err != nil {
		return nil, err
	}
	for _, event := range remaining {
		if !r.writeEvent(event, isResponsesTerminalType(responsesEventType(event))) && !toolCallCompletedCancellation {
			return nil, r.streamWriteErr
		}
	}
	if err := pipeline.FlushAttachedStreamHooks(common.SafetyContext(r.in.GinCtx)); err != nil {
		return nil, err
	}

	r.logCompletion()

	if !r.committed && toolCallCompletedCancellation {
		if err := r.commitStream(true); err != nil {
			return nil, err
		}
	}
	// 返回上游 usage 快照；仅在上游完全没有 usage 时返回受限的本地补全值。
	if r.hasUsage {
		return r.upstreamUsage.snapshot(false), nil
	}
	return r.collectedUsage.snapshot(true), nil
}

func (r *responsesStreamRun) logCompletion() {
	if !r.envCfg.Current().EnableResponseLogs {
		return
	}
	log.Printf("[Responses-Stream] Responses 流式响应完成: %dms", time.Since(r.in.StartTime).Milliseconds())

	loggedUsage := r.upstreamUsage
	if !r.hasUsage {
		loggedUsage = r.collectedUsage
	}
	if r.hasUsage || loggedUsage.InputTokens > 0 || loggedUsage.OutputTokens > 0 {
		log.Printf("[Responses-Stream-Token] InputTokens=%d, OutputTokens=%d, CacheCreation=%d, CacheRead=%d, CacheCreation5m=%d, CacheCreation1h=%d, CacheTTL=%s",
			loggedUsage.InputTokens, loggedUsage.OutputTokens,
			loggedUsage.CacheCreationInputTokens, loggedUsage.CacheReadInputTokens,
			loggedUsage.CacheCreation5mInputTokens, loggedUsage.CacheCreation1hInputTokens,
			loggedUsage.CacheTTL)
	}

	if r.synthesizer != nil {
		synthesizedContent := r.synthesizer.GetSynthesizedContent()
		parseFailed := r.synthesizer.IsParseFailed()
		if synthesizedContent != "" && !parseFailed {
			r.recordStreamLog(strings.TrimSpace(synthesizedContent), "合成正文", r.synthesizer.Truncated())
		} else if r.logBuffer.Len() > 0 {
			r.recordStreamLog(r.logBuffer.String(), "原始流", r.logBuffer.Truncated)
		}
	} else if r.logBuffer.Len() > 0 {
		r.recordStreamLog(r.logBuffer.String(), "原始流", r.logBuffer.Truncated)
	}
}

func (r *responsesStreamRun) recordStreamLog(content, label string, truncated bool) {
	if r.envCfg.ShouldLog("debug") {
		log.Printf("[Responses-Stream] requestId=%s attemptId=%s %s=%d 字节；内容见结构化日志",
			logger.RequestIDFromContext(r.in.GinCtx.Request.Context()),
			logger.AttemptIDFromContext(r.in.GinCtx.Request.Context()), label, len(content))
	}
	logger.RecordStreamSynth(r.in.GinCtx.Request.Context(), "Responses", content, truncated)
}

// isClientDisconnectError 判断是否为客户端断开连接错误
func isClientDisconnectError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset")
}
