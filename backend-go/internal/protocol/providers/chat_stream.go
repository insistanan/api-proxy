// Chat SSE → Claude SSE 流式状态机（Messages 入口 → OpenAI Chat 上游）。
//
// 从 openai.go 的 HandleStreamResponseCtx 巨型闭包重构为独立 struct，行为契约：
//   - 懒发送 message_start（首个带 model 的 chunk 时发出）。
//   - reasoning_content / reasoning / thinking 默认映射为独立 thinking block；
//     d70d8be 的隐藏决策改为显式 hide 配置，正文标签仅在渠道开启解析时拆分。
//   - 工具调用按上游 index 聚合，定稿并校验完整身份与参数后才交付。
//   - finish_reason 只关闭块并记 pendingStopReason（去重），message_delta 延迟
//     到流尾（[DONE] / scanner 结束）统一发送——保证其后到达的 usage chunk
//     不丢，usage 三桶换算在 normalizeOpenAIUsage。
//   - 上游错误只 fail（消费端 ProcessStreamEvents 统一写 error 事件并按协议
//     补终止序列），不再伪造 message_stop。
package providers

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

// chatToClaudeStreamState 聚合一次 Chat 上游流的全部转换状态。
// 单 goroutine 顺序使用，不加锁。
type chatToClaudeStreamState struct {
	// 块索引分配
	blocks claudeStreamBlocks

	// 文本块状态
	textDeltaBuffer        strings.Builder
	hideReasoning          bool
	parseEmbeddedReasoning bool
	hasDedicatedReasoning  bool
	hasEmbeddedReasoning   bool
	hasAssistantText       bool
	hasToolCalls           bool
	embeddedReasoning      embeddedReasoningParser

	// 完成判据与工具校验不依赖可丢弃的推理缓存。
	capture             *chatReasoningCapture
	toolCallAccumulator map[int]*contract.ToolCallBuffer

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

type chatReasoningCapture struct {
	bytes           int
	text, reasoning strings.Builder
	toolCalls       []types.OpenAIToolCall
}

// 超限后释放整轮快照，不能用正文前缀或部分工具调用登记推理内容。
func (s *chatToClaudeStreamState) reserveCapture(n int) bool {
	if s.capture == nil {
		return false
	}
	if n > MaxReasoningCacheEntryBytes-s.capture.bytes {
		s.capture = nil
		return false
	}
	s.capture.bytes += n
	return true
}

func newChatToClaudeStreamState() *chatToClaudeStreamState {
	return &chatToClaudeStreamState{
		toolCallAccumulator: make(map[int]*contract.ToolCallBuffer),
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

	root, firstChoice, hasChoice, ok := s.decodeChatChunk(jsonStr)
	if !ok {
		return nil
	}
	// finish_reason 后只吸收 usage，不能重新打开正文或工具块。
	if s.pendingStopReason != "" {
		return nil
	}
	if !hasChoice {
		return nil
	}

	var out []string

	// 首个有效 chunk 发 message_start
	if !s.messageStartEmitted {
		if m := root.Get("model"); m.Type == gjson.String {
			s.streamModel = m.Str
		}
		out = append(out, s.emitMessageStart())
	}

	delta := firstChoice.Get("delta")
	if delta.IsObject() {
		// 推理与正文独立输出，兼容 reasoning / thinking 别名。
		if reasoningContent := extractOpenAIReasoningContentGJSON(delta); reasoningContent != "" {
			if s.hasEmbeddedReasoning {
				s.streamFailed = true
				s.streamError = fmt.Errorf("%w：上游在嵌入思考之后又返回独立推理字段，无法保证原始推理历史一致", codec.ErrInvalidEvent)
				return nil
			}
			s.hasDedicatedReasoning = true
			out = s.appendReasoning(out, reasoningContent)
		}

		// 文本内容
		if content := delta.Get("content"); content.Type == gjson.String && content.Str != "" {
			if s.parseEmbeddedReasoning {
				parts := s.embeddedReasoning.feed(content.Str)
				out = s.appendContentParts(out, parts)
			} else {
				out = s.appendAssistantText(out, content.Str)
			}
		}

		// 工具调用。空 tool_calls: [] 不能关闭文本块（部分上游在文本 delta 中携带），
		// 否则 Claude Code 会把连续文本拆成多个 content block。
		if toolCalls := delta.Get("tool_calls"); toolCalls.IsArray() && toolCalls.Get("0").Exists() {
			// 工具调用是正文边界，标签尾部必须先定稿，不能延迟到工具块之后。
			tail, ok := s.finishEmbedded()
			if !ok {
				return nil
			}
			out = s.appendContentParts(out, tail)
			out = s.blocks.reasoning.stop(out)
			out = s.appendCloseTextBlock(out)
			toolCalls.ForEach(func(_, tc gjson.Result) bool {
				return s.accumulateToolCallGJSON(tc)
			})
			if s.streamFailed {
				return nil
			}
		}
	}

	// finish_reason：只关闭块 + 记 stopReason（首个生效），message_delta 延迟到流尾。
	// 不再因 tool_use 提前结束流——其后可能还有 usage chunk。
	if fr := firstChoice.Get("finish_reason"); fr.Type == gjson.String && fr.Str != "" && fr.Str != "none" && fr.Str != "null" {
		completion, err := contract.Finish("openai", fr.Str)
		if err != nil {
			s.streamFailed, s.streamError = true, err
			return nil
		}
		tail, ok := s.finishEmbedded()
		if !ok {
			return nil
		}
		out = s.appendContentParts(out, tail)
		out = s.blocks.reasoning.stop(out)
		out = s.appendCloseTextBlock(out)
		out = s.appendCloseAllToolCalls(out)
		if s.streamFailed {
			return nil
		}
		if s.pendingStopReason == "" {
			s.pendingStopReason = completion.ClaudeStopReason(fr.Str == "tool_calls" || fr.Str == "function_call")
		}
	}

	return out
}

// decodeChatChunk 单次 gjson 校验并解析一行 Chat SSE 数据，合并 usage；失败时写入 streamFailed/streamError 并返回 ok=false。
func (s *chatToClaudeStreamState) decodeChatChunk(jsonStr string) (gjson.Result, gjson.Result, bool, bool) {
	if !gjson.Valid(jsonStr) {
		s.streamFailed = true
		s.streamError = fmt.Errorf("%w：解析 Chat SSE 数据失败: 无效 JSON", codec.ErrInvalidEvent)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	root := gjson.Parse(jsonStr)
	if !root.IsObject() {
		s.streamFailed = true
		s.streamError = fmt.Errorf("%w：上游 Chat SSE 数据不是 JSON 对象", codec.ErrInvalidEvent)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	if err := contract.ResponseContentResult("openai", root); err != nil {
		s.streamFailed, s.streamError = true, contract.ResponseValidationError(codec.ErrInvalidEvent, err)
		return gjson.Result{}, gjson.Result{}, false, false
	}

	if usageNode := root.Get("usage"); usageNode.Exists() && usageNode.IsObject() {
		if mergeOpenAIUsageFromGJSON(usageNode, &s.streamUsage) {
			s.hasStreamUsage = true
		}
	}

	// 上游错误：只标记失败，事件由消费端统一写（ProcessStreamEvents 的
	// BuildStreamErrorEvent 会按协议补终止序列）。不再伪造 message_stop。
	if errNode := root.Get("error"); errNode.Exists() && errNode.Type != gjson.Null {
		s.streamFailed = true
		s.streamError = NewUpstreamStreamFailedError(isStreamModelCapacity(jsonStr), jsonStr)
		return gjson.Result{}, gjson.Result{}, false, false
	}

	var firstChoice gjson.Result
	choiceCount := 0
	if choices := root.Get("choices"); choices.IsArray() {
		choices.ForEach(func(_, v gjson.Result) bool {
			if choiceCount == 0 {
				firstChoice = v
			}
			choiceCount++
			return choiceCount < 2
		})
		if choiceCount > 1 {
			s.streamFailed = true
			s.streamError = fmt.Errorf("%w：Chat 转 Messages 不支持多个 choice", codec.ErrResponseConversion)
			return gjson.Result{}, gjson.Result{}, false, false
		}
		if choiceCount == 1 {
			if !firstChoice.IsObject() {
				s.streamFailed = true
				s.streamError = fmt.Errorf("%w：Chat choice 必须是对象", codec.ErrInvalidEvent)
				return gjson.Result{}, gjson.Result{}, false, false
			}
			if idx := firstChoice.Get("index"); idx.Exists() && idx.Type != gjson.Null && (idx.Type != gjson.Number || idx.Float() != 0) {
				s.streamFailed = true
				s.streamError = contract.CandidateIndexError(idx, "Chat 转 Messages")
				return gjson.Result{}, gjson.Result{}, false, false
			}
		}
	}
	return root, firstChoice, choiceCount == 1, true
}

// finishEmbedded 定稿嵌入思考标签的尾部；失败时写入 streamFailed/streamError 并返回 ok=false。
// 事件拼接留在 ProcessLine：out 一旦传入未内联的函数，编译器就不能再用栈缓冲，每个流会多 1 次分配。
func (s *chatToClaudeStreamState) finishEmbedded() ([]reasoningTextPart, bool) {
	tail, err := s.embeddedReasoning.finish()
	if err != nil {
		s.streamFailed = true
		s.streamError = fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
		return nil, false
	}
	return tail, true
}

func (s *chatToClaudeStreamState) accumulateToolCallGJSON(tool gjson.Result) bool {
	if !tool.IsObject() {
		s.streamFailed, s.streamError = true, fmt.Errorf("%w：上游 Chat 工具增量必须是对象", codec.ErrInvalidEvent)
		return false
	}
	index := 0
	if idx := tool.Get("index"); idx.Exists() {
		if idx.Type != gjson.Number || idx.Float() < 0 || idx.Float() != float64(idx.Int()) {
			s.streamFailed, s.streamError = true, fmt.Errorf("%w：上游 Chat 工具索引必须是非负整数", codec.ErrInvalidEvent)
			return false
		}
		index = int(idx.Int())
	}
	call := s.toolCallAccumulator[index]
	if call == nil {
		call = &contract.ToolCallBuffer{}
		s.toolCallAccumulator[index] = call
	}
	if id := tool.Get("id"); id.Type == gjson.String {
		call.CallID = id.Str
	}
	if fn := tool.Get("function"); fn.IsObject() {
		var name, arguments string
		if n := fn.Get("name"); n.Type == gjson.String {
			name = n.Str
		}
		if a := fn.Get("arguments"); a.Type == gjson.String {
			arguments = a.Str
		}
		call.AppendChatFragments(name, arguments)
	}
	return true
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
		s.streamError = fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
		return nil
	}
	out := s.appendContentParts(nil, tail)
	// 正常结束却只有推理内容，客户端得不到回答。保留长度截断语义，
	// 也不误伤只调用工具的有效回合；错误交给消费端输出并记录失败。
	if (s.hasDedicatedReasoning || s.hasEmbeddedReasoning) && !s.hasAssistantText &&
		!s.hasToolCalls && len(s.toolCallAccumulator) == 0 && (s.pendingStopReason == "" || s.pendingStopReason == "end_turn") {
		s.streamFailed = true
		s.streamError = &UpstreamStreamFailedError{Payload: "上游模型仅返回思考内容，没有回复正文或工具调用；请重试或更换模型", cause: codec.ErrEmptyResponse}
		return nil
	}
	out = s.appendCloseTextBlock(out)
	out = s.blocks.reasoning.stop(out)
	out = s.appendCloseAllToolCalls(out)
	if s.streamFailed {
		return nil
	}
	s.messageStopEmitted = true
	if s.hasToolCalls && (s.pendingStopReason == "" || s.pendingStopReason == "end_turn") {
		s.pendingStopReason = "tool_use"
	}
	if s.messageStartEmitted {
		if s.pendingStopReason == "" {
			s.pendingStopReason = "end_turn"
		}
		if delta := s.emitMessageDelta(); delta != "" {
			out = append(out, delta)
		}
	}
	out = append(out, sse.ClaudeStop())
	return out
}

func (s *chatToClaudeStreamState) appendContentParts(out []string, parts []reasoningTextPart) []string {
	for _, part := range parts {
		if part.thinking {
			if s.hasDedicatedReasoning {
				continue
			}
			s.hasEmbeddedReasoning = true
			out = s.appendReasoning(out, part.text)
			continue
		}
		out = s.appendAssistantText(out, part.text)
	}
	return out
}

func (s *chatToClaudeStreamState) appendAssistantText(out []string, text string) []string {
	s.hasAssistantText = s.hasAssistantText || strings.TrimSpace(text) != ""
	if s.reserveCapture(len(text)) {
		s.capture.text.WriteString(text)
	}
	out = s.blocks.reasoning.stop(out)
	out = s.blocks.text.start(out, &s.blocks, sse.ClaudeTextStart)
	s.textDeltaBuffer.WriteString(text)
	if shouldFlushOpenAITextDelta(s.textDeltaBuffer.String(), text) {
		out = s.appendFlushTextDelta(out)
	}
	return out
}

func (s *chatToClaudeStreamState) appendReasoning(out []string, text string) []string {
	if s.reserveCapture(len(text)) {
		s.capture.reasoning.WriteString(text)
	}
	if s.hideReasoning || text == "" {
		return out
	}
	out = s.appendCloseTextBlock(out)
	out = s.blocks.reasoning.start(out, &s.blocks, sse.ClaudeThinkingStart)
	return append(out, sse.ClaudeThinking(s.blocks.reasoning.index, text))
}

// Failed 报告本次流是否以错误告终（上游 error 事件）。
func (s *chatToClaudeStreamState) Failed() bool { return s.streamFailed }

// Completed 要求有效消息与协议定稿信号，允许兼容上游仅用 [DONE] 收尾。
func (s *chatToClaudeStreamState) Completed() bool {
	return s.messageStartEmitted && (s.doneSeen || s.pendingStopReason != "")
}

func (s *chatToClaudeStreamState) emitMessageStart() string {
	s.messageStartEmitted = true
	return sse.ClaudeStart(fmt.Sprintf("msg_%s", uuid.New().String()), s.streamModel, map[string]interface{}{"input_tokens": 0, "output_tokens": 1})
}

func (s *chatToClaudeStreamState) appendFlushTextDelta(out []string) []string {
	if !s.blocks.text.active || s.textDeltaBuffer.Len() == 0 {
		return out
	}
	event := sse.ClaudeText(s.blocks.text.index, s.textDeltaBuffer.String())
	s.textDeltaBuffer.Reset()
	return append(out, event)
}

func (s *chatToClaudeStreamState) appendCloseTextBlock(out []string) []string {
	return s.blocks.text.stop(s.appendFlushTextDelta(out))
}

func (s *chatToClaudeStreamState) appendCloseAllToolCalls(out []string) []string {
	n := len(s.toolCallAccumulator)
	if n == 0 {
		return out
	}
	var singleIdx [1]int
	var indices []int
	if n == 1 {
		for k := range s.toolCallAccumulator {
			singleIdx[0] = k
		}
		indices = singleIdx[:]
	} else {
		indices = slices.Sorted(maps.Keys(s.toolCallAccumulator))
	}
	// 同批全部校验后才交付，避免部分工具已被客户端执行。
	for _, index := range indices {
		call := s.toolCallAccumulator[index]
		if strings.TrimSpace(call.CallID) == "" || strings.TrimSpace(call.Name) == "" {
			s.streamFailed, s.streamError = true, fmt.Errorf("%w：上游 Chat 工具 %d 缺少调用 ID 或名称", codec.ErrInvalidEvent, index)
			return nil
		}
		arguments := call.Arguments.String()
		if !gjson.Valid(arguments) || !gjson.Parse(arguments).IsObject() {
			s.streamFailed, s.streamError = true, fmt.Errorf("%w：上游 Chat 工具 %d 的参数不是有效 JSON 对象", codec.ErrInvalidEvent, index)
			return nil
		}
	}
	for _, index := range indices {
		call := s.toolCallAccumulator[index]
		arguments := call.Arguments.String()
		s.hasToolCalls = true
		if s.reserveCapture(ReasoningToolOverhead + len(call.CallID) + len(call.Name) + len(arguments)) {
			s.capture.toolCalls = append(s.capture.toolCalls, types.OpenAIToolCall{
				ID: strings.Clone(call.CallID), Type: "function",
				Function: types.OpenAIToolCallFunction{Name: strings.Clone(call.Name), Arguments: arguments},
			})
		}
		blockIndex := s.blocks.takeIndex()
		out = append(out,
			sse.ClaudeToolStart(blockIndex, call.CallID, call.Name),
			sse.ClaudeToolInput(blockIndex, arguments),
			sse.ClaudeBlockStop(blockIndex),
		)
	}
	clear(s.toolCallAccumulator)
	return out
}

func (s *chatToClaudeStreamState) emitMessageDelta() string {
	if s.messageDeltaEmitted {
		return ""
	}
	if s.pendingStopReason == "" {
		s.pendingStopReason = "end_turn"
	}
	s.messageDeltaEmitted = true
	return claudeDeltaWithOpenAIUsage(s.pendingStopReason, s.streamUsage, s.hasStreamUsage)
}
