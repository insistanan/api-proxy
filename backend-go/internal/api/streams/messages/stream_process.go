package messages

import (
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/pipeline"
)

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
	} else if !ctx.LoggingEnabled && !ctx.onDemandCompact {
		if handled, err := ctx.tryFastProcessContentBlockDelta(c, w, flusher, event); handled {
			return err
		}
	}

	eventData, hasEventData := ParseSSEEventData(event)
	var eventType string
	if hasEventData {
		eventType, _ = eventData["type"].(string)
	}
	if hasEventData && !ctx.SeenMessageStart {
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
	hasUsage, preserveCompactionUsage := ctx.collectStreamEventUsage(event, eventData, hasEventData, envCfg)

	// 日志缓存（带内存上限保护）
	if hasEventData && ctx.onDemandCompact {
		if err := ctx.Compaction.Observe(eventData); err != nil {
			return err
		}
	}
	ctx.recordStreamEventLog(event, eventData, hasEventData)

	eventToSend := ctx.prepareStreamEventOutput(event, eventData, hasEventData, eventType, hasUsage, preserveCompactionUsage, envCfg, requestBody)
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

func (ctx *Context) collectStreamEventUsage(event string, eventData map[string]interface{}, hasEventData bool, envCfg *config.EnvConfig) (bool, bool) {
	debugResponseLogs := envCfg.ShouldLog("debug") && envCfg.Current().EnableResponseLogs
	var hasUsage, needInputPatch, needOutputPatch bool
	var usageData CollectedUsageData
	if hasEventData {
		hasUsage, needInputPatch, needOutputPatch, usageData = CheckEventUsageStatusFromData(eventData, debugResponseLogs)
	} else {
		hasUsage, needInputPatch, needOutputPatch, usageData = CheckEventUsageStatus(event, debugResponseLogs)
	}
	preserveCompactionUsage := ctx.preserveUsage || len(usageData.Iterations) > 0 || len(ctx.UpstreamUsage.Iterations) > 0
	needPatch := (needInputPatch || needOutputPatch) && !preserveCompactionUsage
	if !hasUsage {
		return false, preserveCompactionUsage
	}
	if !ctx.HasUsage {
		ctx.HasUsage = true
		ctx.NeedTokenPatch = (needPatch || ctx.LowQuality) && !preserveCompactionUsage
		if debugResponseLogs && needPatch && !hasMessageEventType(event, "message_delta") {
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
	return true, preserveCompactionUsage
}

func (ctx *Context) recordStreamEventLog(event string, eventData map[string]interface{}, hasEventData bool) {
	if !ctx.LoggingEnabled {
		return
	}
	//nolint:errcheck // 内存日志缓冲写入不会失败
	_, _ = ctx.LogBuffer.WriteString(event)
	if ctx.Synthesizer == nil {
		return
	}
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

func (ctx *Context) prepareStreamEventOutput(
	event string,
	eventData map[string]interface{},
	hasEventData bool,
	eventType string,
	hasUsage bool,
	preserveCompactionUsage bool,
	envCfg *config.EnvConfig,
	requestBody []byte,
) string {
	eventToSend := event
	isMsgStart := false
	if hasEventData {
		isMsgStart = eventType == "message_start"
	} else {
		isMsgStart = IsMessageStartEvent(event)
	}
	if isMsgStart {
		ctx.SeenMessageStart = true
		// 处理 message_start 事件：补全空 id 和检查 model 一致性（可选）
		if ctx.RequestModel != "" {
			eventToSend = PatchMessageStartEvent(eventToSend, ctx.RequestModel, envCfg.RewriteResponseModel, envCfg.ShouldLog("debug") && envCfg.Current().EnableResponseLogs)
		}
	}

	eventHasUsage := hasUsage
	if !hasEventData {
		eventHasUsage = HasEventWithUsage(event)
	}
	if ctx.NeedTokenPatch && eventHasUsage && !preserveCompactionUsage {
		if hasMessageEventType(event, "message_delta", "message_stop") {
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
			debugResponseLogs := envCfg.ShouldLog("debug") && envCfg.Current().EnableResponseLogs
			if hasEventData {
				PatchTokensInEventData(eventData, inputTokens, outputTokens, debugResponseLogs)
				eventToSend = ReplaceSSEData(eventToSend, eventData)
			} else {
				eventToSend = PatchTokensInEvent(eventToSend, inputTokens, outputTokens, debugResponseLogs)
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
	if eventHasUsage && !preserveCompactionUsage {
		if corrected, ok := ctx.sanityCheckMessageStreamInputTokens(eventToSend, requestBody, envCfg.Current().EnableResponseLogs); ok {
			eventToSend = corrected
		}
	}
	return eventToSend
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
			if ctx.ContentBlockTypes == nil {
				ctx.ContentBlockTypes = make(map[int]string)
			}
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
	key := func() string {
		if index, exists := data["index"]; exists {
			return "messages.content_block." + strings.TrimSpace(fmt.Sprint(index))
		}
		return "messages.content_block.default"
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
			fragment := streamToolArgumentFragment{key: key(), name: name}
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
			toolArguments = append(toolArguments, streamToolArgumentFragment{key: key(), fragment: fragment})
		}
	}
	return text, toolArguments
}
