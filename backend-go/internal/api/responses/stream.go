package responses

import (
	"bufio"
	"bytes"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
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

var (
	responsesReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, 64*1024)
		},
	}
	responsesUsagePrefixNeedle = []byte(`"usage`)
)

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
	in                 responsesStreamInput
	envCfg             *config.EnvConfig
	enableResponseLogs bool
	debugResponseLogs  bool

	synthesizer    *codec.StreamSynthesizer
	logBuffer      logbody.Buffer
	loggingEnabled bool

	reader         *bufio.Reader
	flusher        http.Flusher
	streamStarted  bool
	converterState any

	closeUpstream func()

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

	bufferedEvents  []string
	bufferedBytes   int
	buffering       bool
	sawUpstreamData bool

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
	defer run.closeUpstream()
	defer run.sessionCollector.reader.Release()
	return run.run()
}

func newResponsesStreamRun(in responsesStreamInput) (*responsesStreamRun, error) {
	envCfg := common.RequestLogEnv(in.GinCtx, in.EnvConfig)
	enableResponseLogs := envCfg.Current().EnableResponseLogs
	run := &responsesStreamRun{
		in:                 in,
		envCfg:             envCfg,
		enableResponseLogs: enableResponseLogs,
		debugResponseLogs:  enableResponseLogs && envCfg.ShouldLog("debug"),
	}
	if run.enableResponseLogs {
		log.Printf("[Responses-Stream] Responses 流式响应开始: %dms, 状态: %d",
			time.Since(in.StartTime).Milliseconds(), in.Resp.StatusCode)
	}

	run.logBuffer = logbody.Buffer{Limit: logger.StreamLogLimit(in.GinCtx.Request.Context(), run.enableResponseLogs)}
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
	closeUpstream, err := common.OpenUpstreamStream(in.GinCtx, in.Resp, "Responses")
	if err != nil {
		return nil, err
	}
	reader := responsesReaderPool.Get().(*bufio.Reader)
	reader.Reset(in.Resp.Body)
	run.reader = reader
	run.closeUpstream = func() {
		reader.Reset(nil)
		responsesReaderPool.Put(reader)
		closeUpstream()
	}
	run.sessionCollector = newResponsesStreamSessionCollector()
	// Chat 与 Gemini 转换后的事件只剩未缓存余量，总量与无法归属的缓存要从上游原始行读取。
	run.readReported = in.UpstreamType == converters.ResponsesUpstreamOpenAI ||
		in.UpstreamType == converters.ResponsesUpstreamGemini
	run.bufferedEvents = make([]string, 0, 64)
	run.buffering = true
	return run, nil
}

func (r *responsesStreamRun) run() (usage *types.Usage, resultErr error) {
	defer r.attachUsageFallback(&usage, &resultErr)

	for {
		if err := pipeline.AttachedStreamVetoError(common.ProxyContext(r.in.GinCtx)); err != nil {
			return nil, err
		}

		line, upstreamEvent, finalizing, readErr, fatalErr, skip := r.readLine()
		if fatalErr != nil {
			return nil, fatalErr
		}
		if skip {
			continue
		}
		if err := pipeline.AttachedStreamVetoError(common.ProxyContext(r.in.GinCtx)); err != nil {
			return nil, err
		}
		if upstreamEvent.Data != "" {
			r.sawUpstreamData = true
		}
		r.collectReportedUsage(line)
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
			return nil, fmt.Errorf("%w（流式）: %w", codec.ErrResponseConversion, err)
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
func (r *responsesStreamRun) readLine() (line string, upstreamEvent codec.SSEEvent, finalizing bool, readErr, fatalErr error, skip bool) {
	readErr = r.streamReadErr
	if readErr == nil {
		upstreamEvent, readErr = codec.ReadSSEEvent(r.in.GinCtx.Request.Context(), r.reader)
		var rawLine string
		rawLine, fatalErr = upstreamEvent.DataLineWithReadError(readErr)
		if fatalErr != nil {
			return "", upstreamEvent, false, readErr, fatalErr, false
		}
		if upstreamEvent.Raw != "" {
			line = rawLine
		}
		if upstreamEvent.Raw != "" && rawLine == "" && readErr == nil && r.in.UpstreamType != converters.ResponsesUpstreamResponses {
			return "", upstreamEvent, false, readErr, nil, true
		}
	}

	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	finalizing = len(line) == 0 && readErr != nil
	if payload, isData := codec.ParseSSEDataLine(line); isData &&
		payload == codec.SSEDoneMarker && r.in.UpstreamType == converters.ResponsesUpstreamGemini {
		finalizing = true
	}
	return line, upstreamEvent, finalizing, readErr, nil, false
}

func (r *responsesStreamRun) collectReportedUsage(line string) {
	if !r.readReported || !strings.Contains(line, `"usage`) {
		return
	}
	payload, ok := codec.ParseSSEDataLine(line)
	if !ok {
		return
	}
	payloadBytes := []byte(payload)
	if !bytes.Contains(payloadBytes, responsesUsagePrefixNeedle) {
		return
	}
	if snapshot := reportedUpstreamUsage(r.in.UpstreamType, payloadBytes); snapshot != nil {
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
		info, err := inspectResponsesStreamEvent(event, r.debugResponseLogs)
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
				log.Printf("[Responses-Stream] 检测到空响应，buffered=%d, written=%v",
					len(r.bufferedEvents), r.in.GinCtx.Writer.Written())
				if r.enableResponseLogs {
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
			if r.debugResponseLogs && info.needPatch {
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
	safety := common.ProxyContext(r.in.GinCtx)
	return pipeline.InspectAttachedSSEEvent(safety, eventToSend, func(index int, data map[string]any) error {
		fragments, err := responsesToolFragments(index, data)
		if err != nil {
			return err
		}
		for _, fragment := range fragments {
			switch {
			case fragment.rawInput:
				err = pipeline.FeedAttachedStreamToolInput(safety, fragment.key, fragment.fragment, fragment.snapshot, fragment.name)
			case fragment.snapshot:
				err = pipeline.FeedAttachedStreamToolArgumentsSnapshot(safety, fragment.key, fragment.fragment, fragment.name)
			default:
				err = pipeline.FeedAttachedStreamToolArgumentsForKey(safety, fragment.key, fragment.fragment, fragment.name)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
