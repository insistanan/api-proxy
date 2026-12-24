// 本文件是 Claude 协议流式响应的主链路：Context 等上下文类型的定义、
// HandleStreamResponse / ProcessStreamEvents 事件循环（读上游 -> 观测/修补 -> 写客户端）。
// 同包其余职责：单事件处理与安全馈送 stream_process.go，delta 零反射快路径
// stream_delta_fast.go，事件判定与构造 stream_events.go，usage 检测/修补
// stream_usage_detect.go / stream_usage_patch.go，thinking 与工具调用累积
// stream_reasoning.go，结束收尾与日志 stream_log.go。
package messages

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/api/streams"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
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
	ToolCalls                map[int]*StreamToolCall
	ReasoningScope           string                    // 会话、渠道及模型限定的推理缓存范围
	ReasoningCache           *providers.ReasoningCache // 注入的推理缓存实例
	reasoningCaptureBytes    int
	reasoningCaptureDisabled bool
	// IdleControl 为 nil 时不切换上游空闲超时阶段。
	IdleControl *httpclient.StreamIdleControl

	requestEstimatedTokens    int
	requestHasOpaqueMedia     bool
	requestTokenAnalysisReady bool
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
		LoggingEnabled: limit > 0,
		LogBuffer:      logbody.Buffer{Limit: limit},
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

// HandleStreamResponse 处理流式响应（Messages API）
func HandleStreamResponse(
	c *common.Context,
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
	stopVeto := pipeline.BindAttachedStreamVeto(common.ProxyContext(c), resp.Body)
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
		err := fmt.Errorf("%w: upstream returned non-stream response (Content-Type: %s): %s",
			codec.ErrUnexpectedFormat, resp.Header.Get("Content-Type"), snippet)
		if readErr == nil && len(bodySnippet) < 512 && upstreamreq.IsUpstreamErrorEnvelope(bodySnippet) {
			return nil, &codec.ResponseEnvelopeError{Payload: bodySnippet, Err: err}
		}
		return nil, err
	}

	wrappedBody, err := common.DecodeUpstreamStream(c, resp, "Messages")
	if err != nil {
		return nil, err
	}
	if wrappedBody != nil {
		defer common.CloseUpstreamStream(wrappedBody, "Messages")
	}

	// 使用带 ctx 的流式方法：客户端断连时 ctx 取消，
	// provider goroutine 在向 eventChan 发送事件时 select ctx.Done() 立即退出，
	// 杜绝"缓冲写满后永久阻塞"的 goroutine/上游连接泄漏。
	eventChan, errChan, err := provider.HandleStreamResponseCtx(streamCtx, resp.Body)
	if err != nil {
		return nil, err
	}

	events := upstreamMessageEvents{data: eventChan, failures: errChan}
	firstEvent, err := events.firstContentEvent(c)
	if err != nil {
		return nil, err
	}

	// Commit 阶段：成功收到有效首包后，正式向客户端写入响应头与状态码
	upstreamreq.ForwardResponseHeaders(resp.Header, c.Writer)
	common.SetSSEHeaders(c)
	c.Status(http.StatusOK)

	w := c.Writer
	var flusher http.Flusher = w

	ctx := NewStreamContext(c.Request.Context(), envCfg)
	proxyCtx := common.ProxyContext(c)
	// Chat 转换器需在隐藏思考之前采集原文；同一轮不能再从出口事件采集第二份。
	if _, capturedByProvider := provider.(*providers.OpenAIProvider); !capturedByProvider {
		ctx.ReasoningScope = providers.ReasoningCacheScope(proxyCtx.State.ConversationID, upstream, requestModel)
		ctx.ReasoningCache = proxyCtx.Services.ReasoningCache
	}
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

	usage, processErr := processStreamEvents(c, w, flusher, &events, ctx, envCfg, startTime, requestBody)
	if processErr == nil {
		processErr = ctx.cacheClaudeReasoning(c.Request.Context())
	}
	return usage, processErr
}

type upstreamMessageEvents struct {
	data       <-chan string
	failures   <-chan error
	pendingErr error
}

// 等收完事件和错误两个通道再报告上游错误，否则已排队的正文可能丢失。
func (s *upstreamMessageEvents) next(c *common.Context, terminalDelivered bool) (string, bool, error) {
	requestCtx := c.Request.Context()
	cancelled := requestCtx.Done()
	if terminalDelivered {
		cancelled = nil
	}
	safety := common.ProxyContext(c)
	for s.data != nil || s.failures != nil {
		select {
		case <-cancelled:
			return "", false, requestCtx.Err()
		case <-pipeline.AttachedStreamVetoDone(safety):
			return "", false, pipeline.NewStreamVetoError()
		case event, ok := <-s.data:
			if err := pipeline.AttachedStreamVetoError(safety); err != nil {
				return "", false, err
			}
			if ok {
				return event, true, nil
			}
			s.data = nil
		case failure, ok := <-s.failures:
			if err := pipeline.AttachedStreamVetoError(safety); err != nil {
				return "", false, err
			}
			if !ok {
				s.failures = nil
			} else if failure != nil {
				s.pendingErr = errors.Join(s.pendingErr, failure)
			}
		}
	}
	return "", false, nil
}

// 不提交响应头就读到错误时，上层仍然可以切换候选渠道。
func (s *upstreamMessageEvents) firstContentEvent(c *common.Context) (string, error) {
	for {
		event, ok, err := s.next(c, false)
		if err != nil {
			return "", err
		}
		if !ok {
			if s.pendingErr != nil {
				return "", s.pendingErr
			}
			return "", fmt.Errorf("upstream stream closed without sending any events: %w: %w", codec.ErrEmptyResponse, io.ErrUnexpectedEOF)
		}
		if err := streamEventError(event); err != nil {
			return "", err
		}
		if !isStreamControlEvent(event) {
			return event, nil
		}
	}
}

func processStreamEvents(
	c *common.Context, w http.ResponseWriter, flusher http.Flusher,
	events *upstreamMessageEvents,
	ctx *Context, envCfg *config.EnvConfig, startTime time.Time,
	requestBody []byte,
) (*types.Usage, error) {
	ctx.bindCompaction(requestBody)
	for {
		event, ok, err := events.next(c, ctx.TerminalDelivered)
		if err != nil {
			if err == c.Request.Context().Err() {
				ctx.ClientGone = true
				if envCfg.ShouldLog("info") {
					log.Printf("[Messages-Stream] 客户端上下文已取消: %v", err)
				}
			}
			logPartialResponse(c, ctx, envCfg)
			return ctx.upstreamUsageSnapshot(), err
		}
		if !ok {
			break
		}
		if err := ProcessStreamEvent(c, w, flusher, event, ctx, envCfg, requestBody); err != nil {
			return ctx.upstreamUsageSnapshot(), ctx.failStream(c, w, flusher, envCfg, err)
		}
	}
	if events.pendingErr != nil {
		return ctx.upstreamUsageSnapshot(), ctx.failStream(c, w, flusher, envCfg, events.pendingErr)
	}
	remaining, err := pipeline.DrainAttachedStreamRestoration(common.ProxyContext(c))
	if err != nil {
		return ctx.upstreamUsageSnapshot(), err
	}
	for _, pendingEvent := range remaining {
		if err := ctx.writeEvent(c, w, flusher, pendingEvent); err != nil {
			return ctx.upstreamUsageSnapshot(), err
		}
	}
	if err := pipeline.FlushAttachedStreamHooks(common.ProxyContext(c)); err != nil {
		return ctx.upstreamUsageSnapshot(), err
	}
	if ctx.onDemandCompact && !ctx.Compaction.Complete {
		return ctx.upstreamUsageSnapshot(), fmt.Errorf("%w：Claude 压缩流缺少完整终态，保留旧历史", codec.ErrStreamIncomplete)
	}
	return logStreamCompletion(c, ctx, envCfg, startTime), nil
}
