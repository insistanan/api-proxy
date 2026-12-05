// Chat SSE → Claude SSE 流式状态机（Messages 入口 → OpenAI Chat 上游）。
//
// 从 openai.go 的 HandleStreamResponseCtx 巨型闭包重构为独立 struct，行为契约：
//   - 懒发送 message_start（首个带 model 的 chunk 时发出）。
//   - reasoning_content / reasoning / thinking 默认映射为独立 thinking block；
//     d70d8be 的隐藏决策改为显式 hide 配置，正文标签仅在渠道开启解析时拆分。
//   - 工具调用按上游 index 聚合，延迟 start（id/name 未齐先缓存 arguments）。
//   - finish_reason 只关闭块并记 pendingStopReason（去重），message_delta 延迟
//     到流尾（[DONE] / scanner 结束）统一发送——保证其后到达的 usage chunk
//     不丢，usage 三桶换算在 normalizeOpenAIUsage。
//   - 上游错误只 fail（消费端 ProcessStreamEvents 统一写 error 事件并按协议
//     补终止序列），不再伪造 message_stop。
package providers

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

// chatToClaudeStreamState 聚合一次 Chat 上游流的全部转换状态。
// 单 goroutine 顺序使用，不加锁。
type chatToClaudeStreamState struct {
	// 块索引分配
	nextBlockIndex int

	// 文本块状态
	textBlockStarted       bool
	textBlockIndex         int
	textDeltaBuffer        strings.Builder
	thinkingBlockStarted   bool
	thinkingBlockIndex     int
	hideReasoning          bool
	parseEmbeddedReasoning bool
	reasoningScope         string
	hasDedicatedReasoning  bool
	hasEmbeddedReasoning   bool

	// reasoning / 正文累积（缓存用；assistantTextBuffer 刻意不复用
	// textDeltaBuffer，后者在 closeTextBlock 时会 Reset）
	reasoningDeltaBuffer strings.Builder
	assistantTextBuffer  strings.Builder
	embeddedReasoning    embeddedReasoningParser

	// 工具调用聚合：上游 index → 累加器
	toolCallAccumulator map[int]*ToolCallAccumulator
	// 供缓存快照的完整工具调用（index 有序导出）
	assistantToolCalls map[int]types.OpenAIToolCall

	// message_start / 收尾状态
	messageStartEmitted bool
	streamModel         string
	streamUsage         types.Usage
	hasStreamUsage      bool
	pendingStopReason   string
	messageDeltaEmitted bool
	messageStopEmitted  bool
	streamFailed        bool
	streamError         error
	doneSeen            bool
}

func newChatToClaudeStreamState() *chatToClaudeStreamState {
	return &chatToClaudeStreamState{
		textBlockIndex:      -1,
		toolCallAccumulator: make(map[int]*ToolCallAccumulator),
		assistantToolCalls:  make(map[int]types.OpenAIToolCall),
	}
}

// ProcessLine 处理一行上游 SSE，返回要发给客户端的 Claude SSE 事件串。
// 返回的每个元素都是完整事件（含 event: 前缀与尾部空行）。
func (s *chatToClaudeStreamState) ProcessLine(line string) []string {
	if s.streamFailed || s.messageStopEmitted {
		return nil
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	jsonStr, isData := codec.ParseSSEDataLine(line)
	if !isData || jsonStr == "" {
		return nil
	}
	if jsonStr == codec.SSEDoneMarker {
		s.doneSeen = true
		return s.Finish()
	}

	var chunk map[string]interface{}
	if !s.decodeChatChunk(jsonStr, &chunk) {
		return nil
	}
	// finish_reason 后只吸收 usage，不能重新打开正文或工具块。
	if s.pendingStopReason != "" {
		return nil
	}

	var out []string
	choices, ok := chunk["choices"].([]interface{})
	if !ok || len(choices) == 0 {
		return nil
	}
	choice, ok := choices[0].(map[string]interface{})
	if !ok {
		return nil
	}

	// 首个有效 chunk 发 message_start
	if !s.messageStartEmitted {
		if m, ok := chunk["model"].(string); ok {
			s.streamModel = m
		}
		out = append(out, s.emitMessageStart())
	}

	delta, ok := choice["delta"].(map[string]interface{})
	if !ok {
		delta = nil
	}

	// 推理与正文独立输出，兼容 reasoning / thinking 别名。
	if reasoningContent := extractOpenAIReasoningContent(delta); reasoningContent != "" {
		if s.hasEmbeddedReasoning {
			s.streamFailed = true
			s.streamError = fmt.Errorf("上游在嵌入思考之后又返回独立推理字段，无法保证原始推理历史一致")
			return nil
		}
		s.hasDedicatedReasoning = true
		out = append(out, s.acceptReasoning(reasoningContent)...)
	}

	// 文本内容
	if content, ok := delta["content"].(string); ok && content != "" {
		parts := []reasoningTextPart{{text: content}}
		if s.parseEmbeddedReasoning {
			parts = s.embeddedReasoning.feed(content)
		}
		out = append(out, s.acceptContentParts(parts)...)
	}

	// 工具调用。空 tool_calls: [] 不能关闭文本块（部分上游在文本 delta 中携带），
	// 否则 Claude Code 会把连续文本拆成多个 content block。
	if toolCalls, ok := delta["tool_calls"].([]interface{}); ok && len(toolCalls) > 0 {
		// 工具调用是正文边界，标签尾部必须先定稿，不能延迟到工具块之后。
		tail, ok := s.finishEmbedded()
		if !ok {
			return nil
		}
		out = append(out, s.acceptContentParts(tail)...)
		out = append(out, s.closeThinkingBlock()...)
		out = append(out, s.closeTextBlock()...)
		for _, tc := range toolCalls {
			acc, ok := s.accumulateToolCall(tc)
			if !ok {
				continue
			}
			if ensureChatToolCallStarted(s, acc) {
				out = append(out, emitPendingChatToolArgumentDelta(acc)...)
			}
		}
	}

	// finish_reason：只关闭块 + 记 stopReason（首个生效），message_delta 延迟到流尾。
	// 不再因 tool_use 提前结束流——其后可能还有 usage chunk。
	if finishReason, ok := choice["finish_reason"].(string); ok && finishReason != "" && finishReason != "none" && finishReason != "null" {
		tail, ok := s.finishEmbedded()
		if !ok {
			return nil
		}
		out = append(out, s.acceptContentParts(tail)...)
		out = append(out, s.closeThinkingBlock()...)
		out = append(out, s.closeTextBlock()...)
		out = append(out, s.closeAllToolCalls()...)
		if s.pendingStopReason == "" {
			s.pendingStopReason = chatStopReasonFromFinish(finishReason)
		}
	}

	return out
}

// decodeChatChunk 校验并解析一行 Chat SSE 数据，合并 usage；失败时写入 streamFailed/streamError 并返回 ok=false。
func (s *chatToClaudeStreamState) decodeChatChunk(jsonStr string, chunkOut *map[string]interface{}) bool {
	if err := contract.ResponseContent("openai", []byte(jsonStr)); err != nil {
		s.streamFailed, s.streamError = true, err
		return false
	}
	if err := json.Unmarshal([]byte(jsonStr), chunkOut); err != nil {
		s.streamFailed = true
		s.streamError = fmt.Errorf("解析 Chat SSE 数据失败: %w", err)
		return false
	}
	chunk := *chunkOut
	if chunk == nil {
		s.streamFailed = true
		s.streamError = fmt.Errorf("上游 Chat SSE 数据不是 JSON 对象")
		return false
	}

	if mergeOpenAIUsageFromChunk(chunk, &s.streamUsage) {
		s.hasStreamUsage = true
	}

	// 上游错误：只标记失败，事件由消费端统一写（ProcessStreamEvents 的
	// BuildStreamErrorEvent 会按协议补终止序列）。不再伪造 message_stop。
	if upstreamError, ok := chunk["error"]; ok && upstreamError != nil {
		s.streamFailed = true
		s.streamError = NewUpstreamStreamFailedError(upstreamreq.IsUpstreamModelCapacityErrorBody([]byte(jsonStr)), jsonStr)
		return false
	}
	if choices, ok := chunk["choices"].([]interface{}); ok && len(choices) > 0 {
		if len(choices) != 1 {
			s.streamFailed = true
			s.streamError = fmt.Errorf("Chat 转 Messages 不支持多个 choice")
			return false
		}
		choice, ok := choices[0].(map[string]interface{})
		if !ok || (choice["index"] != nil && choice["index"] != float64(0)) {
			s.streamFailed = true
			s.streamError = fmt.Errorf("Chat 转 Messages 只支持 index 为 0 的 choice")
			return false
		}
	}
	return true
}

// finishEmbedded 定稿嵌入思考标签的尾部；失败时写入 streamFailed/streamError 并返回 ok=false。
// 事件拼接留在 ProcessLine：out 一旦传入未内联的函数，编译器就不能再用栈缓冲，每个流会多 1 次分配。
func (s *chatToClaudeStreamState) finishEmbedded() ([]reasoningTextPart, bool) {
	tail, err := s.embeddedReasoning.finish()
	if err != nil {
		s.streamFailed = true
		s.streamError = err
		return nil, false
	}
	return tail, true
}

// accumulateToolCall 按上游 index 聚合单个工具调用增量；元素不是对象时返回 ok=false。
func (s *chatToClaudeStreamState) accumulateToolCall(tc interface{}) (*ToolCallAccumulator, bool) {
	toolCall, ok := tc.(map[string]interface{})
	if !ok {
		return nil, false
	}
	index := 0
	if idx, ok := toolCall["index"].(float64); ok {
		index = int(idx)
	}
	acc, exists := s.toolCallAccumulator[index]
	if !exists {
		acc = &ToolCallAccumulator{BlockIndex: -1}
		s.toolCallAccumulator[index] = acc
	}
	if id, ok := toolCall["id"].(string); ok {
		acc.ID = id
	}
	if function, ok := toolCall["function"].(map[string]interface{}); ok {
		if name, ok := function["name"].(string); ok {
			acc.Name = name
		}
		if args, ok := function["arguments"].(string); ok {
			acc.Arguments += args
		}
	}
	s.assistantToolCalls[index] = types.OpenAIToolCall{
		ID:   acc.ID,
		Type: "function",
		Function: types.OpenAIToolCallFunction{
			Name:      acc.Name,
			Arguments: acc.Arguments,
		},
	}
	return acc, true
}

// Finish 流结束（[DONE] 或 scanner EOF）时的统一收尾，只执行一次。
func (s *chatToClaudeStreamState) Finish() []string {
	if s.streamFailed || !s.Completed() {
		// 错误流：不伪造成功收尾（message_delta/message_stop 由错误路径处理）。
		return nil
	}
	if s.messageStopEmitted {
		return nil
	}
	tail, err := s.embeddedReasoning.finish()
	if err != nil {
		s.streamFailed = true
		s.streamError = err
		return nil
	}
	out := s.acceptContentParts(tail)
	// 正常结束却只有推理内容，客户端得不到回答。保留长度截断语义，
	// 也不误伤只调用工具的有效回合；错误交给消费端输出并记录失败。
	if s.reasoningDeltaBuffer.Len() > 0 && strings.TrimSpace(s.assistantTextBuffer.String()) == "" &&
		len(s.assistantToolCalls) == 0 && (s.pendingStopReason == "" || s.pendingStopReason == "end_turn") {
		s.streamFailed = true
		s.streamError = NewUpstreamStreamFailedError(false, "上游模型仅返回思考内容，没有回复正文或工具调用；请重试或更换模型")
		return nil
	}
	s.messageStopEmitted = true

	out = append(out, s.closeTextBlock()...)
	out = append(out, s.closeThinkingBlock()...)
	out = append(out, s.closeAllToolCalls()...)
	if s.messageStartEmitted {
		if s.pendingStopReason == "" {
			s.pendingStopReason = "end_turn"
		}
		if delta := s.emitMessageDelta(); delta != "" {
			out = append(out, delta)
		}
	}
	out = append(out, sse.Event{Name: "message_stop", Payload: sse.ClaudeMessageStop{Type: "message_stop"}}.Encode())
	return out
}

func (s *chatToClaudeStreamState) acceptContentParts(parts []reasoningTextPart) []string {
	var out []string
	for _, part := range parts {
		if part.thinking {
			if s.hasDedicatedReasoning {
				continue
			}
			s.hasEmbeddedReasoning = true
			out = append(out, s.acceptReasoning(part.text)...)
			continue
		}
		out = append(out, s.closeThinkingBlock()...)
		s.assistantTextBuffer.WriteString(part.text)
		if !s.textBlockStarted {
			s.textBlockIndex = s.nextBlockIndex
			s.nextBlockIndex++
			s.textBlockStarted = true
			out = append(out, s.emitTextBlockStart())
		}
		s.textDeltaBuffer.WriteString(part.text)
		if shouldFlushOpenAITextDelta(s.textDeltaBuffer.String(), part.text) {
			out = append(out, s.flushTextDelta()...)
		}
	}
	return out
}

func (s *chatToClaudeStreamState) acceptReasoning(text string) []string {
	s.reasoningDeltaBuffer.WriteString(text)
	if s.hideReasoning || text == "" {
		return nil
	}
	out := s.closeTextBlock()
	if !s.thinkingBlockStarted {
		s.thinkingBlockIndex = s.nextBlockIndex
		s.nextBlockIndex++
		s.thinkingBlockStarted = true
		out = append(out, sse.Event{Name: "content_block_start", Payload: sse.ClaudeContentBlockStart{
			Type: "content_block_start", Index: s.thinkingBlockIndex,
			ContentBlock: sse.ClaudeThinkingBlock{Type: "thinking"},
		}}.Encode())
	}
	return append(out, sse.Event{Name: "content_block_delta", Payload: sse.ClaudeContentBlockDelta{
		Type: "content_block_delta", Index: s.thinkingBlockIndex,
		Delta: sse.ClaudeThinkingDelta{Type: "thinking_delta", Thinking: text},
	}}.Encode())
}

func (s *chatToClaudeStreamState) closeThinkingBlock() []string {
	if !s.thinkingBlockStarted {
		return nil
	}
	s.thinkingBlockStarted = false
	return []string{emitChatContentBlockStop(s.thinkingBlockIndex)}
}

// Failed 报告本次流是否以错误告终（上游 error 事件）。
func (s *chatToClaudeStreamState) Failed() bool { return s.streamFailed }

// Completed 要求有效消息与协议定稿信号，允许兼容上游仅用 [DONE] 收尾。
func (s *chatToClaudeStreamState) Completed() bool {
	return s.messageStartEmitted && (s.doneSeen || s.pendingStopReason != "")
}

// SnapshotAssistantMessage 导出本轮 assistant 消息（供错误路径登记缓存等用途）。
func chatStopReasonFromFinish(finishReason string) string {
	switch finishReason {
	case "tool_calls", "function_call":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

func (s *chatToClaudeStreamState) emitMessageStart() string {
	s.messageStartEmitted = true
	return sse.Event{Name: "message_start", Payload: sse.ClaudeMessageStart{
		Type: "message_start",
		Message: sse.ClaudeMessage{
			ID:      fmt.Sprintf("msg_%s", uuid.New().String()),
			Type:    "message",
			Role:    "assistant",
			Content: []interface{}{},
			Model:   s.streamModel,
			Usage:   map[string]interface{}{"input_tokens": 0, "output_tokens": 1},
		},
	}}.Encode()
}

func (s *chatToClaudeStreamState) emitTextBlockStart() string {
	return sse.Event{Name: "content_block_start", Payload: sse.ClaudeContentBlockStart{
		Type: "content_block_start", Index: s.textBlockIndex,
		ContentBlock: sse.ClaudeTextBlock{Type: "text"},
	}}.Encode()
}

func (s *chatToClaudeStreamState) emitTextDelta(text string) string {
	if text == "" {
		return ""
	}
	return sse.Event{Name: "content_block_delta", Payload: sse.ClaudeContentBlockDelta{
		Type: "content_block_delta", Index: s.textBlockIndex,
		Delta: sse.ClaudeTextDelta{Type: "text_delta", Text: text},
	}}.Encode()
}

func (s *chatToClaudeStreamState) flushTextDelta() []string {
	if !s.textBlockStarted || s.textDeltaBuffer.Len() == 0 {
		return nil
	}
	event := s.emitTextDelta(s.textDeltaBuffer.String())
	s.textDeltaBuffer.Reset()
	if event == "" {
		return nil
	}
	return []string{event}
}

func (s *chatToClaudeStreamState) closeTextBlock() []string {
	if !s.textBlockStarted {
		return nil
	}
	out := s.flushTextDelta()
	out = append(out, emitChatContentBlockStop(s.textBlockIndex))
	s.textBlockStarted = false
	s.textBlockIndex = -1
	return out
}

// emitChatToolCallStart 发送工具调用 content_block_start（要求 acc 已分配块索引）。
func emitChatToolCallStart(acc *ToolCallAccumulator) string {
	return sse.Event{Name: "content_block_start", Payload: sse.ClaudeContentBlockStart{
		Type: "content_block_start", Index: acc.BlockIndex,
		ContentBlock: sse.ClaudeToolUseBlock{Type: "tool_use", ID: acc.ID, Name: acc.Name, Input: map[string]interface{}{}},
	}}.Encode()
}

func emitChatToolArgumentDelta(acc *ToolCallAccumulator, partialJSON string) string {
	if partialJSON == "" {
		return ""
	}
	return sse.Event{Name: "content_block_delta", Payload: sse.ClaudeContentBlockDelta{
		Type: "content_block_delta", Index: acc.BlockIndex,
		Delta: sse.ClaudeInputJSONDelta{Type: "input_json_delta", PartialJSON: partialJSON},
	}}.Encode()
}

func emitChatContentBlockStop(index int) string {
	return sse.Event{Name: "content_block_stop", Payload: sse.ClaudeContentBlockStop{
		Type: "content_block_stop", Index: index,
	}}.Encode()
}

// ensureChatToolCallStarted 延迟 start：id/name 未齐时不发 start 事件，
// arguments 先缓存在 acc；凑齐后分配块索引、发 start 并补发已缓存的 arguments。
func ensureChatToolCallStarted(s *chatToClaudeStreamState, acc *ToolCallAccumulator) bool {
	if acc == nil {
		return false
	}
	if acc.Started {
		return true
	}
	if acc.ID == "" || acc.Name == "" {
		return false
	}
	acc.BlockIndex = s.nextBlockIndex
	s.nextBlockIndex++
	acc.Started = true
	return true
}

// emitPendingChatToolArgumentDelta 发出 acc 中尚未下发的 arguments 增量。
// 调用前提：ensureChatToolCallStarted 已返回 true（start 事件已发或本调用链发出）。
func emitPendingChatToolArgumentDelta(acc *ToolCallAccumulator) []string {
	if acc == nil || !acc.Started {
		return nil
	}
	var out []string
	if !acc.StartEventEmitted {
		out = append(out, emitChatToolCallStart(acc))
		acc.StartEventEmitted = true
	}
	if acc.EmittedArgumentLen >= len(acc.Arguments) {
		return out
	}
	if delta := emitChatToolArgumentDelta(acc, acc.Arguments[acc.EmittedArgumentLen:]); delta != "" {
		out = append(out, delta)
	}
	acc.EmittedArgumentLen = len(acc.Arguments)
	return out
}

func (s *chatToClaudeStreamState) closeToolCall(index int) []string {
	acc := s.toolCallAccumulator[index]
	if acc == nil {
		return nil
	}
	var out []string
	if ensureChatToolCallStarted(s, acc) {
		out = append(out, emitPendingChatToolArgumentDelta(acc)...)
		out = append(out, emitChatContentBlockStop(acc.BlockIndex))
	}
	delete(s.toolCallAccumulator, index)
	return out
}

func (s *chatToClaudeStreamState) closeAllToolCalls() []string {
	if len(s.toolCallAccumulator) == 0 {
		return nil
	}
	indexes := make([]int, 0, len(s.toolCallAccumulator))
	for index := range s.toolCallAccumulator {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	var out []string
	for _, index := range indexes {
		out = append(out, s.closeToolCall(index)...)
	}
	return out
}

func snapshotChatAssistantToolCalls(calls map[int]types.OpenAIToolCall) []types.OpenAIToolCall {
	if len(calls) == 0 {
		return nil
	}
	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	toolCalls := make([]types.OpenAIToolCall, 0, len(indexes))
	for _, index := range indexes {
		toolCalls = append(toolCalls, calls[index])
	}
	return toolCalls
}

func (s *chatToClaudeStreamState) emitMessageDelta() string {
	if s.messageDeltaEmitted {
		return ""
	}
	if s.pendingStopReason == "" {
		s.pendingStopReason = "end_turn"
	}
	s.messageDeltaEmitted = true
	return buildOpenAIMessageDeltaEvent(s.pendingStopReason, s.streamUsage, s.hasStreamUsage)
}
