package responses

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
)

// maxBufferedEventBytes 是进入内容阶段前允许暂存的元数据上限。
const maxBufferedEventBytes = 256 * 1024

// responsesStreamInput 汇总一次流式交付的固定输入。
// 用结构体替代长参数列表，调用方不必按位置记住 11 个参数。
type responsesStreamInput struct {
	GinCtx              *gin.Context
	Resp                *http.Response
	UpstreamType        string
	EnvConfig           *config.EnvConfig
	SessionManager      *session.SessionManager
	StartTime           time.Time
	OriginalReq         *types.ResponsesRequest
	OriginalRequestJSON []byte
	UsageRequestJSON    []byte
}

// responsesStreamRun 承载一次流式交付的全部可变状态。
// 事件分派、用量累积、日志与收尾各自成为方法，主循环只负责读取和编排。
type responsesStreamRun struct {
	in     responsesStreamInput
	envCfg *config.EnvConfig

	synthesizer    *codec.StreamSynthesizer
	logBuffer      logbody.Buffer
	loggingEnabled bool

	reader         *bufio.Reader
	flusher        http.Flusher
	streamStarted  bool
	converterState any

	wrappedBody     io.ReadCloser
	stopVeto        func()
	stopBodyBinding func()

	sessionCollector *responsesStreamSessionCollector
	collectedUsage   responsesStreamUsage
	upstreamUsage    responsesStreamUsage
	reportedUsage    *types.Usage
	readReported     bool
	hasUsage         bool
	needTokenPatch   bool

	clientGone        bool
	toolCallDelivered bool
	streamCompleted   bool
	streamWriteErr    error
	streamResponseID  string
	committed         bool

	bufferedEvents []string
	bufferedBytes  int
	buffering      bool

	streamReadErr error
	// idleControl 为 nil 时不切换上游空闲超时阶段。
	idleControl *httpclient.StreamIdleControl
}

// handleStreamSuccess 处理流式响应。
// 未写入客户端的空响应可重试；中途截断、转换失败和写入失败显式上报。
// 在缓冲阶段（尚未收到内容 delta 前），所有 SSE 事件只缓冲不 flush；
// 若最终 response.completed 时 output 为空，则返回 ErrEmptyStreamResponse。
func handleStreamSuccess(in responsesStreamInput) (usage *types.Usage, resultErr error) {
	defer func() { resultErr = common.ReportStreamFailure(in.GinCtx, "responses", resultErr) }()
	run, err := newResponsesStreamRun(in)
	if err != nil {
		return nil, err
	}
	defer run.close()
	return run.run()
}

func newResponsesStreamRun(in responsesStreamInput) (*responsesStreamRun, error) {
	run := &responsesStreamRun{in: in, envCfg: common.RequestLogEnv(in.GinCtx, in.EnvConfig)}
	if run.envCfg.Current().EnableResponseLogs {
		log.Printf("[Responses-Stream] Responses 流式响应开始: %dms, 状态: %d",
			time.Since(in.StartTime).Milliseconds(), in.Resp.StatusCode)
	}

	run.logBuffer = logbody.Buffer{Limit: logger.StreamLogLimit(in.GinCtx.Request.Context(), run.envCfg.Current().EnableResponseLogs)}
	run.loggingEnabled = run.logBuffer.Limit > 0
	if run.loggingEnabled {
		run.synthesizer = codec.NewStreamSynthesizer(in.UpstreamType, run.logBuffer.Limit)
	}

	run.flusher, _ = in.GinCtx.Writer.(http.Flusher)
	// 只有 Responses 原生流的 output_text.done 紧跟文本结束；Chat、Gemini 等转换路径
	// 要等到工具调用或流结束才关闭文本块，工具参数生成期间的沉默会被误判为正文中断。
	if in.UpstreamType == converters.ResponsesUpstreamResponses {
		run.idleControl = httpclient.StreamIdleControlOf(in.Resp)
	}
	run.stopVeto = pipeline.BindAttachedStreamVeto(common.SafetyContext(in.GinCtx), in.Resp.Body)
	run.stopBodyBinding = codec.BindStreamBody(in.GinCtx.Request.Context(), in.Resp.Body)
	if err := run.wrapCompressedBody(); err != nil {
		run.close()
		return nil, err
	}

	run.reader = bufio.NewReaderSize(in.Resp.Body, 64*1024)
	run.sessionCollector = newResponsesStreamSessionCollector()
	// Chat 与 Gemini 转换后的事件只剩未缓存余量，总量与无法归属的缓存要从上游原始行读取。
	run.readReported = in.UpstreamType == converters.ResponsesUpstreamOpenAI ||
		in.UpstreamType == converters.ResponsesUpstreamGemini
	run.bufferedEvents = make([]string, 0, 64)
	run.buffering = true
	return run, nil
}

// wrapCompressedBody 为违规压缩的 SSE 流包装解码 Reader。
// 已强制设置 Accept-Encoding: identity，正常情况下上游不应压缩。
func (r *responsesStreamRun) wrapCompressedBody() error {
	encoding := codec.GetContentEncoding(r.in.Resp.Header)
	if encoding == "" {
		return nil
	}
	log.Printf("[Responses-Stream] 警告: 上游流式响应包含 Content-Encoding: %s，尝试流式解压", encoding)
	wrappedBody, wrapped, wrapErr := codec.WrapStreamReaderIfNeeded(r.in.Resp)
	if wrapErr != nil {
		if err := r.in.GinCtx.Request.Context().Err(); err != nil {
			return err
		}
		return fmt.Errorf("包装 Responses 流式解压 Reader 失败 (%s): %w", encoding, wrapErr)
	}
	if wrapped {
		r.in.Resp.Body = wrappedBody
		r.wrappedBody = wrappedBody
		upstreamreq.StripEntityHeadersForRebuiltBody(r.in.Resp.Header)
	}
	return nil
}

// close 按注册的反序释放包装体、正文绑定与流式否决。
func (r *responsesStreamRun) close() {
	if r.wrappedBody != nil {
		if err := r.wrappedBody.Close(); err != nil {
			log.Printf("[Responses-Stream] 警告: 关闭流式解压 Reader 失败: %v", err)
		}
	}
	if r.stopBodyBinding != nil {
		r.stopBodyBinding()
	}
	if r.stopVeto != nil {
		r.stopVeto()
	}
}

func (r *responsesStreamRun) run() (usage *types.Usage, resultErr error) {
	defer r.attachUsageFallback(&usage, &resultErr)

	for {
		if err := r.checkVeto(); err != nil {
			return nil, err
		}

		rawLine, upstreamEvent, finalizing, readErr, fatalErr, skip := r.readLine()
		if fatalErr != nil {
			return nil, fatalErr
		}
		if skip {
			continue
		}
		if err := pipeline.AttachedStreamVetoError(common.SafetyContext(r.in.GinCtx)); err != nil {
			return nil, err
		}
		line := strings.TrimSuffix(strings.TrimSuffix(string(rawLine), "\n"), "\r")
		r.collectReportedUsage(rawLine)
		if finalizing {
			r.streamReadErr = readErr
			// 工具调用交付后的取消由后面的成功例外处理，不能继续补发完成事件。
			if r.in.GinCtx.Request.Context().Err() != nil {
				break
			}
		}

		if r.loggingEnabled {
			//nolint:errcheck // 内存 buffer 写入不会失败
			r.logBuffer.WriteString(upstreamEvent.Raw)
			if r.synthesizer != nil {
				r.synthesizer.ProcessLine(line)
			}
		}

		events, err := r.convertUpstreamLine(finalizing, line, upstreamEvent)
		if err != nil {
			log.Printf("[Responses-Stream] 流式响应转换失败: %v", err)
			return nil, fmt.Errorf("转换上游流式响应失败: %w", err)
		}
		if usage, err := r.processEvents(events); err != nil {
			return usage, err
		}
		if r.clientGone || r.streamCompleted || finalizing {
			break
		}
		if readErr != nil {
			r.streamReadErr = readErr
		}
	}
	return r.finalize()
}

// readLine 读取一条上游 SSE 事件并判定是否进入定稿阶段。
// skip 对应原实现中“空 data 行且非 Responses 上游”的继续分支。
func (r *responsesStreamRun) readLine() (rawLine []byte, upstreamEvent codec.SSEEvent, finalizing bool, readErr, fatalErr error, skip bool) {
	readErr = r.streamReadErr
	if readErr == nil {
		upstreamEvent, readErr = codec.ReadSSEEvent(r.in.GinCtx.Request.Context(), r.reader)
		var line string
		line, fatalErr = upstreamEvent.DataLine()
		if fatalErr != nil {
			// 读取中断时半截事件必然解析失败，需保留读取错误（如空闲超时）作为真实原因。
			return nil, upstreamEvent, false, readErr, errors.Join(fatalErr, readErr), false
		}
		if upstreamEvent.Raw != "" {
			rawLine = []byte(line)
		}
		if upstreamEvent.Raw != "" && line == "" && readErr == nil && r.in.UpstreamType != converters.ResponsesUpstreamResponses {
			return nil, upstreamEvent, false, readErr, nil, true
		}
	}

	line := strings.TrimSuffix(strings.TrimSuffix(string(rawLine), "\n"), "\r")
	finalizing = len(rawLine) == 0 && readErr != nil
	if payload, isData := codec.ParseSSEDataLine(line); isData &&
		payload == codec.SSEDoneMarker && r.in.UpstreamType == converters.ResponsesUpstreamGemini {
		finalizing = true
	}
	return rawLine, upstreamEvent, finalizing, readErr, nil, false
}

func (r *responsesStreamRun) checkVeto() error {
	select {
	case <-pipeline.AttachedStreamVetoDone(common.SafetyContext(r.in.GinCtx)):
		return pipeline.HandleAttachedStreamVeto(common.SafetyContext(r.in.GinCtx))
	default:
		return nil
	}
}

func (r *responsesStreamRun) collectReportedUsage(rawLine []byte) {
	if !r.readReported {
		return
	}
	payload, ok := codec.ParseSSEDataLineBytes(rawLine)
	// `"usage` 同时匹配 Chat 的 "usage" 与 Gemini 的 "usageMetadata"。
	if !ok || !bytes.Contains(payload, []byte(`"usage`)) {
		return
	}
	if snapshot := reportedUpstreamUsage(r.in.UpstreamType, payload); snapshot != nil {
		r.reportedUsage = snapshot
	}
}

// convertUpstreamLine 把一行上游 SSE 交给对应转换器。
func (r *responsesStreamRun) convertUpstreamLine(finalizing bool, line string, upstreamEvent codec.SSEEvent) ([]string, error) {
	switch {
	case finalizing:
		return converters.FinishUpstreamStreamToResponses(r.in.UpstreamType, r.in.OriginalRequestJSON, &r.converterState)
	case r.in.UpstreamType == converters.ResponsesUpstreamResponses:
		return []string{upstreamEvent.WithDataLine(line)}, nil
	default:
		return converters.ConvertUpstreamStreamLineToResponses(
			r.in.GinCtx.Request.Context(), r.in.UpstreamType, r.in.OriginalReq.Model, r.in.OriginalRequestJSON, []byte(line), &r.converterState,
			common.ResponseToolsForRequest(r.in.GinCtx),
		)
	}
}

// processEvents 处理一条上游事件展开出的全部 Responses 事件。
// 返回 usage 仅用于提交失败时保留已上报统计，其余错误返回 nil。
func (r *responsesStreamRun) processEvents(events []string) (usage *types.Usage, resultErr error) {
	for _, event := range events {
		info, err := inspectResponsesStreamEvent(event, r.envCfg.Current().EnableResponseLogs && r.envCfg.ShouldLog("debug"))
		r.collectUsage(info)
		if err != nil {
			return nil, err
		}
		r.trackContentPhase(info.kind)
		terminal := isResponsesTerminalType(info.kind)
		eventToSend, err := r.prepareEventForClient(event, info.kind)
		if err != nil {
			return nil, err
		}
		if eventToSend == "" {
			continue
		}
		if r.buffering && !r.exitBuffering(eventToSend) {
			if terminal {
				log.Printf("[Responses-Stream] 检测到空响应 (model at capacity)，buffered=%d, written=%v",
					len(r.bufferedEvents), r.in.GinCtx.Writer.Written())
				if r.envCfg.Current().EnableResponseLogs {
					//nolint:errcheck // 内存 buffer 写入不会失败
					r.logBuffer.WriteString(eventToSend)
				}
				return nil, proxycore.NewRetrySameCandidateError(ErrEmptyStreamResponse)
			}
			if r.bufferedBytes > maxBufferedEventBytes {
				log.Printf("[Responses-Stream] 首个内容事件前的元数据超过 %d 字节，停止缓冲", maxBufferedEventBytes)
				r.flushBufferedEvents()
				r.buffering = false
			}
			continue
		}

		deliveredTerminal := terminal
		if eventToSend != event {
			deliveredTerminal = isResponsesTerminalType(responsesEventType(eventToSend))
		}
		if deliveredTerminal {
			r.sessionCollector.consumeEvent(eventToSend)
			if err := r.commitStream(false); err != nil {
				return r.upstreamUsage.snapshot(false), err
			}
		}
		if r.writeEvent(eventToSend, deliveredTerminal) {
			if r.sessionCollector.output.HasCompletedTool() {
				r.toolCallDelivered = true
			}
			if terminal {
				r.streamCompleted = true
			}
		}
	}
	return nil, nil
}

// trackContentPhase 只在文本逐字输出期间收紧上游空闲超时。
// 工具参数可能由跨协议上游整段缓冲后下发，托管工具执行和推理摘要也会长时间沉默，均保持基础超时。
func (r *responsesStreamRun) trackContentPhase(kind string) {
	switch kind {
	case "response.output_text.delta", "response.refusal.delta":
		r.idleControl.EnterContent()
	case "response.output_text.done", "response.refusal.done", "response.content_part.done",
		"response.output_item.added", "response.output_item.done":
		r.idleControl.LeaveContent()
	}
}

// collectUsage 检测并累积事件中的 usage；首见时记录是否需要末尾补齐。
func (r *responsesStreamRun) collectUsage(info responsesStreamEventInfo) {
	if info.hasUsage {
		if !r.hasUsage {
			r.hasUsage = true
			r.needTokenPatch = info.needPatch
			if r.envCfg.Current().EnableResponseLogs && r.envCfg.ShouldLog("debug") && info.needPatch {
				log.Printf("[Responses-Stream-Token] 检测到缺失统计，延迟到流结束补全")
			}
		}
		updateResponsesStreamUsage(&r.collectedUsage, info.usage)
		updateResponsesStreamUsage(&r.upstreamUsage, info.usage)
	}
}

// exitBuffering 在收到首个内容事件时退出缓冲并 flush 暂存事件。
func (r *responsesStreamRun) exitBuffering(event string) bool {
	if !hasResponsesContent(event) {
		r.bufferedEvents = append(r.bufferedEvents, event)
		r.bufferedBytes += len(event)
		return false
	}
	r.flushBufferedEvents()
	r.buffering = false
	return true
}

// prepareEventForClient 完成 usage 注入、ID 清洗与脱敏还原。
func (r *responsesStreamRun) prepareEventForClient(event, kind string) (string, error) {
	eventToSend := event
	native := r.in.UpstreamType == converters.ResponsesUpstreamResponses
	if kind == "response.completed" && (!r.hasUsage || r.needTokenPatch || native) {
		// 仅按 Responses output item 的语义字段估算 output_tokens。
		// 不能把 reasoning/function-call/audio 的 SSE delta 与完整
		// response.completed JSON envelope 混成普通文本，否则无 usage
		// 的上游会把 envelope 字段也算进输出，且大响应会额外占用内存。
		var estimatedOutputTokens int
		if !r.hasUsage || r.needTokenPatch && r.collectedUsage.OutputTokens <= 0 {
			snapshot, err := r.sessionCollector.output.Snapshot()
			if err != nil {
				return "", err
			}
			estimatedOutputTokens = estimateResponsesOutputFromItems(snapshot)
		}
		eventToSend = finalizeResponsesCompletedUsage(
			eventToSend, r.in.UsageRequestJSON, estimatedOutputTokens, &r.collectedUsage,
			r.hasUsage, r.needTokenPatch, native, r.envCfg,
		)
	}
	if r.streamResponseID == "" {
		r.streamResponseID = extractResponsesStreamResponseID(eventToSend)
	}
	if kind == "response.completed" && r.in.OriginalReq != nil &&
		(respitems.ResponsesItemsContainCompactionFromInput(r.in.OriginalReq.Input) ||
			common.RequestState(r.in.GinCtx).PreviousIDDropped) {
		eventToSend = clearResponsesPreviousIDsFromCompletedEvent(eventToSend)
	}
	text, toolArguments, err := extractResponsesStreamSafetyFragments(eventToSend)
	if err != nil {
		return "", err
	}
	if err := pipeline.FeedAttachedStreamText(common.SafetyContext(r.in.GinCtx), text); err != nil {
		return "", err
	}
	for _, toolArgument := range toolArguments {
		var err error
		if toolArgument.rawInput {
			err = pipeline.FeedAttachedStreamToolInput(common.SafetyContext(r.in.GinCtx), toolArgument.key, toolArgument.fragment, toolArgument.snapshot, toolArgument.name)
		} else if toolArgument.snapshot {
			err = pipeline.FeedAttachedStreamToolArgumentsSnapshot(common.SafetyContext(r.in.GinCtx), toolArgument.key, toolArgument.fragment, toolArgument.name)
		} else {
			err = pipeline.FeedAttachedStreamToolArgumentsForKey(common.SafetyContext(r.in.GinCtx), toolArgument.key, toolArgument.fragment, toolArgument.name)
		}
		if err != nil {
			return "", err
		}
	}
	// 会话持久化保存客户端可见的已还原内容；下一轮即使只携带
	// previous_response_id，也会重新经过上行脱敏而不会遗留旧占位符。
	return pipeline.RestoreAttachedSSEEvent(common.SafetyContext(r.in.GinCtx), eventToSend)
}

func (r *responsesStreamRun) startStream() {
	if r.streamStarted {
		return
	}
	upstreamreq.ForwardResponseHeaders(r.in.Resp.Header, r.in.GinCtx.Writer)
	r.in.GinCtx.Header("Content-Type", "text/event-stream")
	r.in.GinCtx.Header("Cache-Control", "no-cache")
	r.in.GinCtx.Header("Connection", "keep-alive")
	r.in.GinCtx.Header("X-Accel-Buffering", "no")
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
	if err := common.WriteStream(r.in.GinCtx.Writer, r.flusher, []byte(event)); err != nil {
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

// hasResponsesContent 判断 SSE 事件是否包含实际 output。兼容只在
// response.completed 中返回完整 output、没有逐段 delta 的上游。
func hasResponsesContent(event string) bool {
	for _, line := range strings.Split(event, "\n") {
		jsonStr, isData := codec.SSEDataJSON(line)
		if !isData {
			continue
		}
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}
		eventType, _ := data["type"].(string)
		if eventType == "response.completed" || eventType == "response.incomplete" {
			if response, ok := data["response"].(map[string]interface{}); ok {
				if output, ok := response["output"].([]interface{}); ok && len(output) > 0 {
					return true
				}
			}
		}
		switch eventType {
		case "response.image_generation_call.partial_image",
			"response.output_text.delta",
			"response.function_call_arguments.delta",
			"response.custom_tool_call_input.delta",
			"response.reasoning_summary_text.delta",
			"response.output_json.delta",
			"response.content_part.delta",
			"response.audio.delta",
			"response.audio_transcript.delta",
			"response.output_item.added",
			"response.output_text.done",
			"response.reasoning_summary_text.done",
			"response.function_call_arguments.done",
			"response.custom_tool_call_input.done",
			"response.output_item.done":
			return true
		}
	}
	return false
}

type responsesStreamEventInfo struct {
	kind      string
	hasUsage  bool
	needPatch bool
	usage     responsesStreamUsage
}

// 改写前的错误、用量和类型共享解码结果；即使事件失败，也保留其中已报告的用量。
func inspectResponsesStreamEvent(event string, enableLog bool) (info responsesStreamEventInfo, firstErr error) {
	typed := false
	for line := range strings.SplitSeq(event, "\n") {
		payload, isData := codec.SSEDataJSON(line)
		if !isData {
			continue
		}
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &data); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("解析 Responses SSE 数据失败: %w", err)
			}
			continue
		}
		if data == nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("上游 Responses SSE 数据不是 JSON 对象")
			}
			continue
		}
		kind, isString := data["type"].(string)
		if !typed && (isString || data["type"] == nil) {
			info.kind, typed = kind, true
		}
		if !info.hasUsage {
			info.hasUsage, info.needPatch, info.usage = responsesEventUsage(data, kind, enableLog)
		}
		if firstErr != nil {
			continue
		}
		failed := kind == "response.failed" || kind == "error" || data["error"] != nil
		if response, ok := data["response"].(map[string]interface{}); ok && response["status"] == "failed" {
			failed = true
		}
		if !failed {
			continue
		}
		if proxycore.IsUpstreamModelCapacityError([]byte(payload)) {
			firstErr = proxycore.NewRetrySameCandidateError(ErrEmptyStreamResponse)
		} else {
			firstErr = fmt.Errorf("upstream stream failed: %s", utils.TruncateErrorPayload(payload))
		}
	}
	return info, firstErr
}

func (u responsesStreamUsage) snapshot(estimated bool) *types.Usage {
	return &types.Usage{
		Estimated:                  estimated,
		UnattributedCacheInput:     u.UnattributedCacheInput,
		InputTotalTokens:           u.InputTotalTokens,
		InputTokens:                u.InputTokens,
		OutputTokens:               u.OutputTokens,
		CacheCreationInputTokens:   u.CacheCreationInputTokens,
		CacheReadInputTokens:       u.CacheReadInputTokens,
		CacheCreation5mInputTokens: u.CacheCreation5mInputTokens,
		CacheCreation1hInputTokens: u.CacheCreation1hInputTokens,
		CacheTTL:                   u.CacheTTL,
	}
}

// responsesStreamUsage 流式响应 usage 收集结构
type responsesStreamUsage struct {
	InputTokens                int
	InputTotalTokens           int
	OutputTokens               int
	TotalTokens                int // 用于检测 total_tokens 是否需要补全
	CacheCreationInputTokens   int
	CacheReadInputTokens       int
	UnattributedCacheInput     *int
	CacheCreation5mInputTokens int
	CacheCreation1hInputTokens int
	CacheTTL                   string
	HasClaudeCache             bool // 是否检测到 Claude 原生缓存字段（区别于 OpenAI cached_tokens）
}

type responsesStreamToolArgumentFragment struct {
	key      string
	fragment string
	name     string
	snapshot bool
	rawInput bool
}

func extractResponsesStreamSafetyFragments(event string) (string, []responsesStreamToolArgumentFragment, error) {
	var text strings.Builder
	toolArguments := make([]responsesStreamToolArgumentFragment, 0)
	for lineIndex, line := range strings.Split(event, "\n") {
		jsonStr, isData := codec.SSEDataJSON(line)
		if !isData {
			continue
		}
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}
		eventType, _ := data["type"].(string)
		delta, _ := data["delta"].(string)
		switch eventType {
		case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.output_json.delta", "response.content_part.delta":
			if delta != "" {
				text.WriteString(delta)
			} else if value, _ := data["text"].(string); value != "" {
				text.WriteString(value)
			}
		case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
			if delta != "" {
				toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
					key:      responsesStreamToolArgumentKey(data, lineIndex),
					fragment: delta,
					rawInput: eventType == "response.custom_tool_call_input.delta",
				})
			}
		case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
			arguments, _ := data["arguments"].(string)
			if eventType == "response.custom_tool_call_input.done" {
				arguments, _ = data["input"].(string)
			}
			toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
				key: responsesStreamToolArgumentKey(data, lineIndex), fragment: arguments, snapshot: true,
				rawInput: eventType == "response.custom_tool_call_input.done",
			})
		case "response.output_item.added", "response.output_item.done":
			item, _ := data["item"].(map[string]interface{})
			itemType, _ := item["type"].(string)
			if itemType != "function_call" && itemType != "custom_tool_call" && itemType != "tool_search_call" {
				continue
			}
			name, _ := item["name"].(string)
			arguments, _ := item["arguments"].(string)
			if itemType == "tool_search_call" {
				if name == "" {
					name = "tool_search"
				}
				var err error
				arguments, err = responsesToolSearchArguments(item)
				if err != nil {
					return "", nil, err
				}
			}
			if itemType == "custom_tool_call" {
				arguments, _ = item["input"].(string)
			}
			toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
				key: responsesStreamToolArgumentKey(data, lineIndex), name: name, fragment: arguments,
				snapshot: eventType == "response.output_item.done" || arguments != "",
				rawInput: itemType == "custom_tool_call",
			})
		case "response.completed", "response.incomplete":
			response, _ := data["response"].(map[string]interface{})
			outputs, _ := response["output"].([]interface{})
			for index, rawItem := range outputs {
				item, _ := rawItem.(map[string]interface{})
				itemType, _ := item["type"].(string)
				if itemType != "function_call" && itemType != "custom_tool_call" && itemType != "tool_search_call" {
					continue
				}
				name, _ := item["name"].(string)
				arguments, _ := item["arguments"].(string)
				if itemType == "tool_search_call" {
					if name == "" {
						name = "tool_search"
					}
					var err error
					arguments, err = responsesToolSearchArguments(item)
					if err != nil {
						return "", nil, err
					}
				}
				if itemType == "custom_tool_call" {
					arguments, _ = item["input"].(string)
				}
				toolArguments = append(toolArguments, responsesStreamToolArgumentFragment{
					key: fmt.Sprintf("responses.tool.%d", index), name: name, fragment: arguments, snapshot: true,
					rawInput: itemType == "custom_tool_call",
				})
			}
		}
	}
	return text.String(), toolArguments, nil
}

func responsesToolSearchArguments(item map[string]interface{}) (string, error) {
	// 同时校验两个业务字段，不能因 arguments 存在而漏过 input。
	values := make(map[string]interface{}, 2)
	for _, field := range []string{"arguments", "input"} {
		if value, exists := item[field]; exists {
			values[field] = value
		}
	}
	if len(values) == 0 {
		return "", nil // added 事件可能尚未携带参数。
	}
	body, err := codec.MarshalJSONNoEscape(values)
	if err != nil {
		return "", fmt.Errorf("编码 Responses 工具搜索参数失败: %w", err)
	}
	return string(body), nil
}

func responsesStreamToolArgumentKey(data map[string]interface{}, fallback int) string {
	for _, field := range []string{"output_index", "item_id", "call_id"} {
		if value, exists := data[field]; exists {
			if key := strings.TrimSpace(fmt.Sprint(value)); key != "" {
				return "responses.tool." + key
			}
		}
	}
	return fmt.Sprintf("responses.tool.default.%d", fallback)
}

func isResponsesTerminalType(kind string) bool {
	return kind == "response.completed" || kind == "response.incomplete"
}

func responsesEventType(event string) string {
	for line := range strings.SplitSeq(event, "\n") {
		payload, isData := codec.SSEDataJSON(line)
		if !isData {
			continue
		}
		var data struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(payload), &data) == nil {
			return data.Type
		}
	}
	return ""
}

func extractResponsesCompletedID(event string) string {
	return extractResponsesStreamResponseIDForTypes(event, map[string]bool{"response.completed": true})
}

func extractResponsesStreamResponseID(event string) string {
	return extractResponsesStreamResponseIDForTypes(event, map[string]bool{
		"response.created":     true,
		"response.in_progress": true,
		"response.incomplete":  true,
		"response.completed":   true,
	})
}

func extractResponsesStreamResponseIDForTypes(event string, allowedTypes map[string]bool) string {
	for _, line := range strings.Split(event, "\n") {
		jsonStr, isData := codec.SSEDataJSON(line)
		if !isData {
			continue
		}

		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		eventType, _ := data["type"].(string)
		if !allowedTypes[eventType] {
			continue
		}

		response, ok := data["response"].(map[string]interface{})
		if ok {
			if responseID, _ := response["id"].(string); strings.TrimSpace(responseID) != "" {
				return strings.TrimSpace(responseID)
			}
		}
		// 少数兼容上游把 response id 放在生命周期事件顶层。只对
		// response.created/in_progress/completed 读取，绝不把 output item
		// 的 id 误当成 response id。
		if responseID, _ := data["id"].(string); strings.TrimSpace(responseID) != "" {
			return strings.TrimSpace(responseID)
		}
	}

	return ""
}

func clearResponsesPreviousIDsFromCompletedEvent(event string) string {
	rewritten, _ := codec.RewriteSSEDataLines(event, func(payload string) (string, bool) {
		var data map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &data); err != nil {
			return "", false
		}
		if data["type"] != "response.completed" {
			return "", false
		}
		changed := false
		for _, key := range []string{"previous_id", "previous_response_id"} {
			if _, exists := data[key]; exists {
				delete(data, key)
				changed = true
			}
		}
		response, ok := data["response"].(map[string]interface{})
		if ok {
			for _, key := range []string{"previous_id", "previous_response_id"} {
				if _, exists := response[key]; exists {
					delete(response, key)
					changed = true
				}
			}
		}
		if !changed {
			return "", false
		}
		patched, err := json.Marshal(data)
		if err != nil {
			return "", false
		}
		return string(patched), true
	})
	return rewritten
}

// isClientDisconnectError 判断是否为客户端断开连接错误
func isClientDisconnectError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset")
}
