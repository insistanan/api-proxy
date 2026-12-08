// 本文件是 Claude 协议流式响应的主链路：Context 等上下文类型的定义、
// HandleStreamResponse / ProcessStreamEvents 事件循环（读上游 -> 观测/修补 -> 写客户端）
// 与单事件处理 ProcessStreamEvent。
// 同包其余职责：事件判定与构造 stream_events.go，usage 检测/修补
// stream_usage_detect.go / stream_usage_patch.go，thinking 与工具调用累积
// stream_reasoning.go，结束收尾与日志 stream_log.go。
package messages

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/streams"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
)

// Context 流处理上下文
type Context struct {
	Compaction        contract.ClaudeCompactionStream
	LogBuffer         logbody.Buffer
	OutputEstimate    tokenusage.IncrementalEstimator
	ResponseText      bytes.Buffer
	Reasoning         bytes.Buffer
	Synthesizer       *codec.StreamSynthesizer
	LoggingEnabled    bool
	ClientGone        bool
	TerminalDelivered bool
	HasUsage          bool
	NeedTokenPatch    bool
	compactionReady   bool
	onDemandCompact   bool
	preserveUsage     bool
	// 客户端出口使用的 token 统计，允许做安全补全和缓存字段整理。
	CollectedUsage CollectedUsageData
	// 上游原始 token 快照，仅用于指标与调用方统计，不接受客户端出口修补。
	UpstreamUsage CollectedUsageData
	// 转换型上游在客户端事件里只下发未缓存余量，上游报告的输入总量从这里单独读取。
	inputTotal providers.StreamInputTotalReporter
	// 用于日志的"续写前缀"（不参与真实转发，只影响 Stream-Synth 输出可读性）
	LogPrefillText string
	// SSE 事件调试追踪
	EventCount        int            // 事件总数
	ContentBlockCount int            // content block 计数
	ContentBlockTypes map[int]string // 每个 block 的类型
	DeliveredBlocks   map[int]string // 已交付且尚未关闭的正文/思考块，与日志开关无关
	// 低质量渠道处理
	RequestModel string // 请求中的 model（用于一致性检查）
	LowQuality   bool   // 是否为低质量渠道
	// 兜底注入
	SeenMessageStart bool // 是否已收到 message_start 事件
	// 最终转换为 Claude SSE 后的工具调用；用于限定来源的历史思考恢复。
	ToolCalls      map[int]*StreamToolCall
	ReasoningScope string // 会话、渠道及模型限定的推理缓存范围
	// IdleControl 为 nil 时不切换上游空闲超时阶段。
	IdleControl *httpclient.StreamIdleControl
}

type StreamToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

// CollectedUsageData 从流事件中收集的 usage 数据
type CollectedUsageData struct {
	Iterations               []types.UsageIteration
	InputTokens              int
	OutputTokens             int
	CacheCreationInputTokens int
	CacheReadInputTokens     int
	// 缓存 TTL 细分
	CacheCreation5mInputTokens int
	CacheCreation1hInputTokens int
	CacheTTL                   string // "5m" | "1h" | "mixed"
	// InputTotalTokens 是上游报告的输入总量（含缓存），只用于观测，不写回客户端事件。
	InputTotalTokens int
}

// NewStreamContext 创建流处理上下文
func NewStreamContext(requestCtx context.Context, envCfg *config.EnvConfig) *Context {
	limit := logger.StreamLogLimit(requestCtx, envCfg.Current().EnableResponseLogs)
	ctx := &Context{
		LoggingEnabled:    limit > 0,
		LogBuffer:         logbody.Buffer{Limit: limit},
		ContentBlockTypes: make(map[int]string),
		ToolCalls:         make(map[int]*StreamToolCall),
	}
	if ctx.LoggingEnabled {
		ctx.Synthesizer = codec.NewStreamSynthesizer("claude", ctx.LogBuffer.Limit)
	}
	return ctx
}

// 压缩设置来自同一份不可变请求；上游返回的 iterations 仍逐事件检查。
func (ctx *Context) bindCompaction(requestBody []byte) {
	if !ctx.compactionReady {
		ctx.onDemandCompact = contract.IsClaudeOnDemandCompaction(requestBody)
		ctx.preserveUsage = ctx.onDemandCompact || tokenusage.PreserveCompactionUsage(requestBody)
		ctx.compactionReady = true
	}
}

// seedSynthesizerFromRequest 将请求里预置的 assistant 文本拼接进合成器（仅用于日志可读性）
//
// Claude Code 的部分内部调用会在 messages 里预置一条 assistant 内容（例如 "{"），让模型只输出“续写”部分。
// 这会导致我们仅基于 SSE delta 合成的日志缺失开头。这里用请求体做一次轻量补齐。
func seedSynthesizerFromRequest(ctx *Context, requestBody []byte) {
	if ctx == nil || ctx.Synthesizer == nil || len(requestBody) == 0 || !gjson.ValidBytes(requestBody) {
		return
	}

	messages := gjson.GetBytes(requestBody, "messages")
	if !messages.IsArray() {
		return
	}
	elems := messages.Array()

	// 只取最后一条 assistant，避免把历史上下文都拼进日志，也不整包反序列化请求体。
	for i := len(elems) - 1; i >= 0; i-- {
		msg := elems[i]
		if !msg.IsObject() || msg.Get("role").Str != "assistant" {
			continue
		}
		content := msg.Get("content")
		if !content.IsArray() {
			return
		}
		var b strings.Builder
		content.ForEach(func(_, block gjson.Result) bool {
			if block.IsObject() && block.Get("type").Str == "text" {
				if text := block.Get("text"); text.Type == gjson.String && text.Str != "" {
					b.WriteString(text.Str)
				}
			}
			return true
		})
		prefill := b.String()
		// 防止把很长的预置内容刷进日志
		if len(prefill) > 0 && len(prefill) <= 256 {
			ctx.LogPrefillText = prefill
		}
		return
	}
}

// SetupStreamHeaders 设置流式响应头
func SetupStreamHeaders(c *gin.Context, resp *http.Response) {
	upstreamreq.ForwardResponseHeaders(resp.Header, c.Writer)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(200)
}

// HandleStreamResponse 处理流式响应（Messages API）
func HandleStreamResponse(
	c *gin.Context,
	resp *http.Response,
	provider providers.Provider,
	envCfg *config.EnvConfig,
	startTime time.Time,
	upstream *config.UpstreamConfig,
	requestBody []byte,
	requestModel string,
) (*types.Usage, error) {
	envCfg = common.RequestLogEnv(c, envCfg)
	defer codec.BindStreamBody(c.Request.Context(), resp.Body)()
	stopVeto := pipeline.BindAttachedStreamVeto(common.SafetyContext(c), resp.Body)
	defer stopVeto()
	streamCtx, cancelStream := context.WithCancel(c.Request.Context())
	defer cancelStream()

	// 校验上游 Content-Type：如果不是 event-stream，说明上游返回了非流式错误内容。
	// 此时还未写响应头，返回 error 可触发 failover。
	if !streams.IsEventStreamResponse(resp) {
		bodySnippet, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		snippet := strings.TrimSpace(string(bodySnippet))
		if readErr != nil {
			snippet = fmt.Sprintf("%s (读取响应片段失败: %v)", snippet, readErr)
		}
		log.Printf("[Messages-Stream] 上游返回非 event-stream Content-Type: %s, body: %s",
			resp.Header.Get("Content-Type"), codec.RedactSensitivePlaceholdersForLog(snippet))
		return nil, fmt.Errorf("upstream returned non-stream response (Content-Type: %s): %s",
			resp.Header.Get("Content-Type"), snippet)
	}

	// 检查流式响应是否含有 Content-Encoding。由于已强制设置 Accept-Encoding: identity，
	// 正常情况下上游不应压缩 SSE；若上游违规压缩，尝试包装流式解码 Reader 以防分块解析失败。
	if encoding := codec.GetContentEncoding(resp.Header); encoding != "" {
		log.Printf("[Messages-Stream] 警告: 上游流式响应包含 Content-Encoding: %s，尝试流式解压", encoding)
		wrappedBody, wrapped, wrapErr := codec.WrapStreamReaderIfNeeded(resp)
		if wrapErr != nil {
			if err := c.Request.Context().Err(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("包装 Messages 流式解压 Reader 失败 (%s): %w", encoding, wrapErr)
		} else if wrapped {
			resp.Body = wrappedBody
			defer wrappedBody.Close()
			upstreamreq.StripEntityHeadersForRebuiltBody(resp.Header)
		}
	}

	// 使用带 ctx 的流式方法：客户端断连时 ctx 取消，
	// provider goroutine 在向 eventChan 发送事件时 select ctx.Done() 立即退出，
	// 杜绝"缓冲写满后永久阻塞"的 goroutine/上游连接泄漏。
	eventChan, errChan, err := provider.HandleStreamResponseCtx(streamCtx, resp.Body)
	if err != nil {
		return nil, err
	}

	// Prime 阶段：在向客户端提交（Commit）响应头前，先预读第一个事件。
	// 若首包到达前上游报错、流异常中断或返回错误信封事件，保持 c.Writer.Written() 为 false，
	// 返回 error 让上层 proxycore 触发 Key/渠道级 Failover。
	var firstEvent string
	var primed bool
	var pendingUpstreamErr error

	for !primed && (eventChan != nil || errChan != nil) {
		select {
		case <-c.Request.Context().Done():
			return nil, c.Request.Context().Err()
		case <-pipeline.AttachedStreamVetoDone(common.SafetyContext(c)):
			return nil, pipeline.HandleAttachedStreamVeto(common.SafetyContext(c))

		case err, ok := <-errChan:
			if vetoErr := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); vetoErr != nil {
				return nil, vetoErr
			}
			if !ok {
				errChan = nil
				continue
			}
			if err != nil {
				pendingUpstreamErr = errors.Join(pendingUpstreamErr, err)
			}

		case event, ok := <-eventChan:
			if err := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); err != nil {
				return nil, err
			}
			if !ok {
				eventChan = nil
				continue
			}
			if err := streamEventError(event); err != nil {
				return nil, err
			}
			if isStreamControlEvent(event) {
				continue
			}
			firstEvent = event
			primed = true
		}
	}

	if !primed {
		if pendingUpstreamErr != nil {
			return nil, pendingUpstreamErr
		}
		return nil, fmt.Errorf("upstream stream closed without sending any events: %w", io.ErrUnexpectedEOF)
	}

	// Commit 阶段：成功收到有效首包后，正式向客户端写入响应头与状态码
	SetupStreamHeaders(c, resp)

	w := c.Writer
	var flusher http.Flusher = w

	ctx := NewStreamContext(c.Request.Context(), envCfg)
	ctx.ReasoningScope = providers.ReasoningCacheScope(common.ProxyContext(c).State.ConversationID, upstream, requestModel)
	ctx.RequestModel = requestModel
	ctx.LowQuality = upstream.LowQuality
	ctx.inputTotal, _ = provider.(providers.StreamInputTotalReporter)
	// 只有 Claude 原生流的 content_block_stop 紧跟文本结束；Chat、Gemini 等转换器
	// 要等到工具调用或流结束才关闭文本块，工具参数生成期间的沉默会被误判为正文中断。
	if _, native := provider.(*providers.ClaudeProvider); native {
		ctx.IdleControl = httpclient.StreamIdleControlOf(resp)
	}
	seedSynthesizerFromRequest(ctx, requestBody)

	// 处理并写出预读的首个事件
	if err := ProcessStreamEvent(c, w, flusher, firstEvent, ctx, envCfg, requestBody); err != nil {
		return ctx.upstreamUsageSnapshot(), ctx.failStream(c, w, flusher, envCfg, err)
	}

	usage, processErr := processStreamEvents(c, w, flusher, eventChan, errChan, ctx, envCfg, startTime, requestBody, pendingUpstreamErr)
	if processErr == nil {
		processErr = ctx.cacheClaudeReasoning(c.Request.Context())
	}
	return usage, processErr
}

// ProcessStreamEvents 处理流事件循环
// 返回值: error 表示流处理过程中是否发生错误（用于调用方决定是否记录失败指标）
func ProcessStreamEvents(
	c *gin.Context,
	w gin.ResponseWriter,
	flusher http.Flusher,
	eventChan <-chan string,
	errChan <-chan error,
	ctx *Context,
	envCfg *config.EnvConfig,
	startTime time.Time,
	requestBody []byte,
) (*types.Usage, error) {
	return processStreamEvents(c, w, flusher, eventChan, errChan, ctx, envCfg, startTime, requestBody, nil)
}

func processStreamEvents(
	c *gin.Context, w gin.ResponseWriter, flusher http.Flusher,
	eventChan <-chan string, errChan <-chan error,
	ctx *Context, envCfg *config.EnvConfig, startTime time.Time,
	requestBody []byte, pendingUpstreamErr error,
) (*types.Usage, error) {
	ctx.bindCompaction(requestBody)
	// 事件和错误由两个通道交付。必须等两者都关闭后才能认定成功，
	// 否则 eventChan 的关闭信号可能抢在已缓冲的错误之前被选中。
	for eventChan != nil || errChan != nil {
		cancelled := c.Request.Context().Done()
		if ctx.TerminalDelivered {
			cancelled = nil
		}
		select {
		case <-cancelled:
			ctx.ClientGone = true
			if envCfg.ShouldLog("info") {
				log.Printf("[Messages-Stream] 客户端上下文已取消: %v", c.Request.Context().Err())
			}
			logPartialResponse(c, ctx, envCfg)
			return ctx.upstreamUsageSnapshot(), c.Request.Context().Err()

		case <-pipeline.AttachedStreamVetoDone(common.SafetyContext(c)):
			// 危险命令 AI 闸门的事后否决：用户在否决窗口内加黑名单，
			// 终止当前流，错误 SSE 和终止序列由协议上层统一写出。
			logPartialResponse(c, ctx, envCfg)
			return ctx.upstreamUsageSnapshot(), pipeline.HandleAttachedStreamVeto(common.SafetyContext(c))

		case event, ok := <-eventChan:
			if err := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); err != nil {
				logPartialResponse(c, ctx, envCfg)
				return ctx.upstreamUsageSnapshot(), err
			}
			if !ok {
				eventChan = nil
				continue
			}
			if err := ProcessStreamEvent(c, w, flusher, event, ctx, envCfg, requestBody); err != nil {
				return ctx.upstreamUsageSnapshot(), ctx.failStream(c, w, flusher, envCfg, err)
			}

		case err, ok := <-errChan:
			if vetoErr := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); vetoErr != nil {
				logPartialResponse(c, ctx, envCfg)
				return ctx.upstreamUsageSnapshot(), vetoErr
			}
			if !ok {
				errChan = nil
				continue
			}
			if err != nil {
				// Provider 先排入的事件必须先交付，避免错误通道抢先导致正文或工具块丢失。
				pendingUpstreamErr = errors.Join(pendingUpstreamErr, err)
			}

		}
	}
	if pendingUpstreamErr != nil {
		return ctx.upstreamUsageSnapshot(), ctx.failStream(c, w, flusher, envCfg, pendingUpstreamErr)
	}
	remaining, err := pipeline.DrainAttachedStreamRestoration(common.SafetyContext(c))
	if err != nil {
		return ctx.upstreamUsageSnapshot(), err
	}
	for _, pendingEvent := range remaining {
		if err := ctx.writeEvent(c, w, flusher, pendingEvent); err != nil {
			return ctx.upstreamUsageSnapshot(), err
		}
	}
	if err := pipeline.FlushAttachedStreamHooks(common.SafetyContext(c)); err != nil {
		return ctx.upstreamUsageSnapshot(), err
	}
	if ctx.onDemandCompact && !ctx.Compaction.Complete {
		return ctx.upstreamUsageSnapshot(), fmt.Errorf("Claude 压缩流缺少完整终态，保留旧历史")
	}
	return logStreamCompletion(c, ctx, envCfg, startTime), nil
}

// ProcessStreamEvent 处理单个流事件
func ProcessStreamEvent(
	c *gin.Context,
	w gin.ResponseWriter,
	flusher http.Flusher,
	event string,
	ctx *Context,
	envCfg *config.EnvConfig,
	requestBody []byte,
) error {
	ctx.bindCompaction(requestBody)
	if err := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); err != nil {
		return err
	}
	if err := streamEventError(event); err != nil {
		return err
	}
	if ctx.TerminalDelivered {
		return nil
	}
	// SSE 事件调试日志
	ctx.EventCount++
	if envCfg.SSEDebugLevel == "full" || envCfg.SSEDebugLevel == "summary" {
		logSSEDebugEvent(ctx, envCfg, event)
	}

	eventData, hasEventData := ParseSSEEventData(event)
	if hasEventData && !ctx.SeenMessageStart {
		eventType, _ := eventData["type"].(string)
		switch eventType {
		case "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop":
			return fmt.Errorf("Messages 流在 message_start 前收到 %s", eventType)
		}
	}
	if hasEventData {
		ctx.trackContentPhase(eventData)
		ctx.captureReasoningContext(eventData)
		if err := feedStreamSafety(c, eventData); err != nil {
			return err
		}
	}

	// 提取文本用于估算 token
	if hasEventData {
		ExtractTextFromEventData(eventData, &ctx.OutputEstimate)
	} else {
		ExtractTextFromEvent(event, &ctx.OutputEstimate)
	}

	// 检测并收集 usage
	var hasUsage, needInputPatch, needOutputPatch bool
	var usageData CollectedUsageData
	if hasEventData {
		hasUsage, needInputPatch, needOutputPatch, usageData = CheckEventUsageStatusFromData(eventData, envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug"))
	} else {
		hasUsage, needInputPatch, needOutputPatch, usageData = CheckEventUsageStatus(event, envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug"))
	}
	preserveCompactionUsage := ctx.preserveUsage || len(usageData.Iterations) > 0 || len(ctx.UpstreamUsage.Iterations) > 0
	needPatch := (needInputPatch || needOutputPatch) && !preserveCompactionUsage
	if hasUsage {
		if !ctx.HasUsage {
			ctx.HasUsage = true
			ctx.NeedTokenPatch = (needPatch || ctx.LowQuality) && !preserveCompactionUsage
			if envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug") && needPatch && !IsMessageDeltaEvent(event) {
				log.Printf("[Messages-Stream-Token] 检测到虚假值, 延迟到流结束修补")
			}
		}
		// Anthropic 标准流通常只在 message_start.message.usage 中报告输入量。
		// 必须保留该值；后续 message_delta 可能只有 output_tokens。
		// 保留一份未经过客户端补全的上游快照。
		if ctx.inputTotal != nil {
			usageData.InputTotalTokens = ctx.inputTotal.StreamInputTotal()
		}
		updateCollectedUsage(&ctx.UpstreamUsage, usageData)
		// 累积收集 usage 数据
		updateCollectedUsage(&ctx.CollectedUsage, usageData)
	}

	// 日志缓存（带内存上限保护）
	if hasEventData && ctx.onDemandCompact {
		if err := ctx.Compaction.Observe(eventData); err != nil {
			return err
		}
	}
	if ctx.LoggingEnabled {
		//nolint:errcheck // 内存日志缓冲写入不会失败
		_, _ = ctx.LogBuffer.WriteString(event)
		if ctx.Synthesizer != nil {
			dataLines := 0
			for line := range strings.SplitSeq(event, "\n") {
				if _, ok := codec.ParseSSEDataLine(strings.TrimSpace(line)); ok {
					dataLines++
				}
			}
			for line := range strings.SplitSeq(event, "\n") {
				if _, isData := codec.ParseSSEDataLine(line); isData && hasEventData && eventData != nil && dataLines == 1 {
					ctx.Synthesizer.ProcessEventData(len(line), eventData)
				} else {
					ctx.Synthesizer.ProcessLine(line)
				}
			}
		}
	}

	// 修补 token
	eventToSend := event

	if IsMessageStartEvent(event) {
		ctx.SeenMessageStart = true
	}

	// 处理 message_start 事件：补全空 id 和检查 model 一致性（可选）
	if IsMessageStartEvent(event) && ctx.RequestModel != "" {
		eventToSend = PatchMessageStartEvent(eventToSend, ctx.RequestModel, envCfg.RewriteResponseModel, envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug"))
	}

	eventHasUsage := hasUsage
	if !hasEventData {
		eventHasUsage = HasEventWithUsage(event)
	}
	if ctx.NeedTokenPatch && eventHasUsage && !preserveCompactionUsage {
		if IsMessageDeltaEvent(event) || IsMessageStopEvent(event) {
			inputTokens := ctx.CollectedUsage.InputTokens
			// Never EstimateRequestTokens(full requestBody) into client usage.
			outputTokens := ctx.CollectedUsage.OutputTokens
			estimatedOutputTokens := ctx.OutputEstimate.Tokens()
			if outputTokens <= 1 && estimatedOutputTokens > outputTokens {
				outputTokens = estimatedOutputTokens
			}

			if outputTokens > ctx.CollectedUsage.OutputTokens {
				ctx.CollectedUsage.OutputTokens = outputTokens
			}

			// 只修补输入、输出量，不推断缓存命中。
			if hasEventData {
				PatchTokensInEventData(eventData, inputTokens, outputTokens, envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug"))
				eventToSend = ReplaceSSEData(eventToSend, eventData)
			} else {
				eventToSend = PatchTokensInEvent(eventToSend, inputTokens, outputTokens, envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug"))
			}
			ctx.NeedTokenPatch = false
		}
	}

	// 上游 usage 合理性校验：中转渠道会双向错报（实测 448KB 请求报 26032、压缩后 24KB 请求
	// 报 209736），而 messages+claude 上游是全代理唯一完全不校验、原样透传的路径。客户端
	// （Cursor/Codex/OpenCode）全拿这个数字决定何时压缩上下文，假值直接表现为
	// 「压缩后立刻又要压缩」或「撞满上限也不压缩」。与估算相差 2 倍且量级 ≥20000 时，
	// 用估算总量重建客户端 usage。正常缓存字段完整保留；缓存量本身不可信时，客户端副本
	// 会同时清理缓存字段，避免留下 input=0、cache_read=20万这种仍然虚假的总量。
	// 只改客户端事件，ctx.UpstreamUsage 保持上游原值用于指标。
	//
	if eventHasUsage && !preserveCompactionUsage {
		if corrected, ok := ctx.sanityCheckMessageStreamInputTokens(eventToSend, requestBody, envCfg.Current().EnableResponseLogs); ok {
			eventToSend = corrected
		}
	}
	eventToSend, err := pipeline.RestoreAttachedSSEEvent(common.SafetyContext(c), eventToSend)
	if err != nil {
		return err
	}
	if eventToSend == "" {
		return nil
	}

	// 转发给客户端
	// 未做 usage / message_start 修补的事件按原文字节转发。未知事件和字段
	// （含 safeguard_results）会留下，这条 Claude 透传路径也不改写 tool_use.id。
	// 需要补 usage 时按 map 重编码，未知字段仍留在 map 里。
	return ctx.writeEvent(c, w, flusher, eventToSend)
}

// trackContentPhase 只在文本块逐字输出期间收紧上游空闲超时。
// 工具参数可能按整个字段缓冲后才下发，思考摘要也会成批到达，二者都保持基础超时。
func (ctx *Context) trackContentPhase(eventData map[string]interface{}) {
	switch eventData["type"] {
	case "content_block_delta":
		if delta, ok := eventData["delta"].(map[string]interface{}); ok && delta["type"] == "text_delta" {
			ctx.IdleControl.EnterContent()
		}
	case "content_block_start", "content_block_stop", "message_delta", "message_stop":
		ctx.IdleControl.LeaveContent()
	}
}

// logSSEDebugEvent 统计内容块并按 SSEDebugLevel 输出事件调试日志；调用方已确认调试级别开启。
func logSSEDebugEvent(ctx *Context, envCfg *config.EnvConfig, event string) {
	eventType, blockIndex, blockType := extractSSEEventInfo(event)
	if eventType == "content_block_start" {
		ctx.ContentBlockCount++
		if blockType != "" {
			ctx.ContentBlockTypes[blockIndex] = blockType
		}
	}
	if envCfg.SSEDebugLevel == "full" {
		log.Printf("[Messages-Stream-Event] #%d 类型=%s 长度=%d block_index=%d block_type=%s",
			ctx.EventCount, eventType, len(event), blockIndex, blockType)
		// 对于 content_block 相关事件，记录详细内容
		if strings.Contains(event, "content_block") {
			log.Printf("[Messages-Stream-Event] 详情: %s", truncateForLog(event, 500))
		}
	}
}

// feedStreamSafety 把事件中的文本与工具参数片段送入内容安全流式检查。
func feedStreamSafety(c *gin.Context, eventData map[string]interface{}) error {
	text, toolArguments := streamSafetyFragments(eventData)
	if err := pipeline.FeedAttachedStreamText(common.SafetyContext(c), text); err != nil {
		return err
	}
	for _, toolArgument := range toolArguments {
		var err error
		if toolArgument.snapshot {
			err = pipeline.FeedAttachedStreamToolArgumentsSnapshot(common.SafetyContext(c), toolArgument.key, toolArgument.fragment, toolArgument.name)
		} else {
			err = pipeline.FeedAttachedStreamToolArgumentsForKey(common.SafetyContext(c), toolArgument.key, toolArgument.fragment, toolArgument.name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type streamToolArgumentFragment struct {
	key      string
	fragment string
	name     string
	snapshot bool
}

func streamSafetyFragments(data map[string]interface{}) (string, []streamToolArgumentFragment) {
	if data == nil {
		return "", nil
	}
	key := "messages.content_block.default"
	if index, exists := data["index"]; exists {
		key = "messages.content_block." + strings.TrimSpace(fmt.Sprint(index))
	}
	var text string
	var toolArguments []streamToolArgumentFragment
	if block, ok := data["content_block"].(map[string]interface{}); ok {
		text, _ = block["text"].(string)
		if block["type"] == "compaction" {
			text, _ = block["content"].(string)
		}
		if block["type"] == "tool_use" {
			name, _ := block["name"].(string)
			fragment := streamToolArgumentFragment{key: key, name: name}
			if input, ok := block["input"].(map[string]interface{}); ok && len(input) > 0 {
				fragment.fragment = string(codec.MustMarshal(input)) // 来自 JSON 解码器，仅包含 JSON 值。
				fragment.snapshot = true
			}
			toolArguments = append(toolArguments, fragment)
		}
	}
	if delta, ok := data["delta"].(map[string]interface{}); ok {
		if delta["type"] == "compaction_delta" {
			fragment, _ := delta["content"].(string)
			text += fragment
		}
		if deltaText, _ := delta["text"].(string); deltaText != "" {
			text += deltaText
		}
		if fragment, _ := delta["partial_json"].(string); fragment != "" {
			toolArguments = append(toolArguments, streamToolArgumentFragment{key: key, fragment: fragment})
		}
	}
	return text, toolArguments
}
