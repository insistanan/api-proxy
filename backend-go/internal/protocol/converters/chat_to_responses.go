package converters

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

// chatToResponsesState 流式转换状态
type chatToResponsesState struct {
	Completion       contract.Completion
	Err              error
	Candidate        *int
	Seq              int
	ResponseID       string
	CreatedAt        int64
	CurrentMsgID     string
	InTextBlock      bool
	InFuncBlock      bool
	FuncArgsBuf      map[int]*strings.Builder // index -> args
	FuncNames        map[int]string           // index -> function name
	FuncCallIDs      map[int]string           // index -> call id
	ToolAdded        map[int]bool
	ToolArgumentSent map[int]int
	TextBuf          strings.Builder
	// reasoning state
	ReasoningActive    bool
	ReasoningItemID    string
	ReasoningBuf       strings.Builder
	ReasoningPartAdded bool
	ReasoningIndex     int
	// usage（完整支持详细字段，参考 claude-code-hub）
	InputTokens     int64
	OutputTokens    int64
	CachedTokens    int64 // input_tokens_details.cached_tokens / cache_read_input_tokens
	ReasoningTokens int64 // output_tokens_details.reasoning_tokens
	ThoughtsTokens  int64 // Gemini thoughtsTokenCount（last-wins，candidates 分支合并进 output_tokens）
	UsageSeen       bool
	// Claude 缓存 TTL 细分
	CacheCreationTokens   int64  // cache_creation_input_tokens
	CacheCreation5mTokens int64  // cache_creation_5m_input_tokens
	CacheCreation1hTokens int64  // cache_creation_1h_input_tokens
	CacheTTL              string // "5m" | "1h" | "mixed"
	// 首次消息标记
	FirstChunk    bool
	FinishPending bool
	Completed     bool
	Failed        bool
	CustomTools   map[string]customToolSpec
}

func newChatToResponsesState() *chatToResponsesState {
	return &chatToResponsesState{
		FuncArgsBuf:      make(map[int]*strings.Builder),
		FuncNames:        make(map[int]string),
		FuncCallIDs:      make(map[int]string),
		ToolAdded:        make(map[int]bool),
		ToolArgumentSent: make(map[int]int),
		FirstChunk:       true,
		Completion:       contract.Completion{Status: "completed"},
	}
}

// seqNext 推进并返回事件序号。
func (st *chatToResponsesState) seqNext() int {
	st.Seq++
	return st.Seq
}

// ConvertOpenAIChatToResponses 将 OpenAI Chat Completions SSE 转换为 Responses SSE 事件
// ctx: 上下文
// modelName: 模型名称
// originalRequestRawJSON: 原始的 Responses API 请求 JSON（用于回显字段）
// requestRawJSON: 转换后的 Chat Completions 请求 JSON
// rawJSON: OpenAI Chat Completions SSE 行
// param: 状态指针（在多次调用间保持状态）
func ConvertOpenAIChatToResponses(ctx context.Context, modelName string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any, toolContexts ...*ResponseToolContext) []string {
	if *param == nil {
		*param = newChatToResponsesState()
	}
	st := (*param).(*chatToResponsesState)
	if st.Completed || st.Failed || st.Err != nil {
		return nil
	}

	// 期望 `data: {..}` 格式（冒号后空格可选，判定走 utils 单一出处）
	payload, isData := codec.ParseSSEDataLineBytes(rawJSON)
	if !isData {
		return []string{}
	}
	rawJSON = payload

	// 检查 [DONE] 标记
	if string(rawJSON) == codec.SSEDoneMarker {
		// 生成完成事件
		return sse.EncodeAll(st.generateCompletedEvents(originalRequestRawJSON))
	}

	root := gjson.ParseBytes(rawJSON)
	if !gjson.ValidBytes(rawJSON) || !root.IsObject() {
		st.Err = fmt.Errorf("chat SSE 必须是有效 JSON 对象")
		return nil
	}
	return sse.EncodeAll(st.applyChatChunk(root, originalRequestRawJSON, toolContexts...))
}

// applyChatChunk 处理单个 Chat chunk，展开为 Responses 事件序列。
func (st *chatToResponsesState) applyChatChunk(root gjson.Result, originalRequestRawJSON []byte, toolContexts ...*ResponseToolContext) []sse.Event {
	// 上游错误 chunk（带 error 字段、无 choices）：转成 response.failed 交给
	// 消费端（responsesStreamEventError 按该 type 上报并终止流），不再静默丢弃
	// 后于 [DONE] 伪造 response.completed。model at capacity 类容量错误的识别
	// 由消费端按事件载荷统一判定。
	if errObj := root.Get("error"); errObj.Exists() && errObj.Type != gjson.Null {
		return st.emitFailedEvent(errObj)
	}

	var out []sse.Event
	// 处理首次 chunk - 初始化身份并发送 response.created / response.in_progress
	if st.FirstChunk {
		st.beginResponse(root, originalRequestRawJSON, toolContexts...)
		out = append(out, st.emitResponseLifecycleEvents()...)
		st.FirstChunk = false
	}

	choices := root.Get("choices")
	if !choices.Exists() || !choices.IsArray() {
		return out
	}
	if len(choices.Array()) > 1 {
		st.Err = fmt.Errorf("chat → Responses 不支持多个候选")
		return nil
	}
	for _, choice := range choices.Array() {
		events := st.applyChoice(choice)
		if events == nil && st.Err != nil {
			return nil
		}
		out = append(out, events...)
	}

	// 处理 usage（完整支持多格式详细字段，参考 claude-code-hub）
	st.collectUsage(root.Get("usage"))
	return out
}

// applyChoice 处理单个 choice 的 delta 与 finish_reason。
func (st *chatToResponsesState) applyChoice(choice gjson.Result) []sse.Event {
	index := int(choice.Get("index").Int())
	if st.Candidate != nil && *st.Candidate != index {
		st.Err = fmt.Errorf("chat 流中出现第二个候选")
		return nil
	}
	st.Candidate = &index
	if st.FinishPending {
		return nil
	}
	delta := choice.Get("delta")

	var out []sse.Event
	// 处理 reasoning_content（OpenAI o1 模型的 reasoning）
	if reasoning := delta.Get("reasoning_content"); reasoning.Exists() && reasoning.String() != "" {
		out = append(out, st.emitReasoningDelta(reasoning.String())...)
	}

	// 处理 content（文本内容）
	if content := delta.Get("content"); content.Exists() && content.String() != "" {
		out = append(out, st.emitTextDelta(content.String())...)
	}

	// 处理 tool_calls
	if toolCalls := delta.Get("tool_calls"); toolCalls.IsArray() {
		out = append(out, st.receiveToolCalls(toolCalls)...)
		if st.Err != nil {
			return nil
		}
	}

	// 处理 finish_reason
	if finishReason := choice.Get("finish_reason").String(); finishReason != "" && finishReason != "null" && finishReason != "none" {
		events, err := st.closeForFinish(finishReason)
		if err != nil {
			st.Err = err
			return nil
		}
		out = append(out, events...)
	}
	return out
}

// beginResponse 从首个 chunk 初始化响应身份与工具集。
func (st *chatToResponsesState) beginResponse(root gjson.Result, originalRequestRawJSON []byte, toolContexts ...*ResponseToolContext) {
	st.CustomTools = responseTools(originalRequestRawJSON, toolContexts...)
	// 从 chunk 中提取 id
	if id := root.Get("id"); id.Exists() {
		st.ResponseID = id.String()
	} else {
		st.ResponseID = fmt.Sprintf("resp_%d", time.Now().UnixNano())
	}
	st.CreatedAt = time.Now().Unix()
}

// emitResponseLifecycleEvents 发送 response.created 与 response.in_progress。
func (st *chatToResponsesState) emitResponseLifecycleEvents() []sse.Event {
	createdEnvelope := map[string]interface{}{
		"id": st.ResponseID, "object": "response", "created_at": st.CreatedAt,
		"status": "in_progress", "background": false, "error": nil, "instructions": "",
	}
	inProgressEnvelope := map[string]interface{}{
		"id": st.ResponseID, "object": "response", "created_at": st.CreatedAt,
		"status": "in_progress",
	}
	return []sse.Event{
		{Name: "response.created", Payload: sse.ResponsesLifecycle{Type: "response.created", SequenceNumber: st.seqNext(), Response: createdEnvelope}},
		{Name: "response.in_progress", Payload: sse.ResponsesLifecycle{Type: "response.in_progress", SequenceNumber: st.seqNext(), Response: inProgressEnvelope}},
	}
}

// emitFailedEvent 把上游错误 chunk 转为 response.failed。
func (st *chatToResponsesState) emitFailedEvent(errObj gjson.Result) []sse.Event {
	st.Failed = true
	envelope := map[string]interface{}{
		"id": st.ResponseID, "object": "response", "created_at": st.CreatedAt,
		"status": "failed", "error": json.RawMessage(errObj.Raw),
	}
	return []sse.Event{{Name: "response.failed", Payload: sse.ResponsesLifecycle{
		Type: "response.failed", SequenceNumber: st.seqNext(), Response: envelope,
	}}}
}

// textOutputIndex 计算 message 块的 output_index：有 reasoning 前缀则为 1，否则为 0。
func (st *chatToResponsesState) textOutputIndex() int {
	if st.ReasoningPartAdded {
		return 1
	}
	return 0
}

// emitReasoningDelta 维护 reasoning block 的开启与增量输出。
func (st *chatToResponsesState) emitReasoningDelta(text string) []sse.Event {
	var out []sse.Event
	if !st.ReasoningActive {
		st.ReasoningActive = true
		st.ReasoningIndex = 0
		st.ReasoningBuf.Reset()
		st.ReasoningItemID = fmt.Sprintf("rs_%s_0", st.ResponseID)

		// response.output_item.added for reasoning
		item := map[string]interface{}{"id": st.ReasoningItemID, "type": "reasoning", "status": "in_progress", "summary": []interface{}{}}
		out = append(out, sse.Event{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
			Type: "response.output_item.added", SequenceNumber: st.seqNext(), OutputIndex: st.ReasoningIndex, Item: item,
		}})

		// response.reasoning_summary_part.added
		out = append(out, sse.Event{Name: "response.reasoning_summary_part.added", Payload: sse.ResponsesReasoningPartAdded{
			Type: "response.reasoning_summary_part.added", SequenceNumber: st.seqNext(), ItemID: st.ReasoningItemID,
			OutputIndex: st.ReasoningIndex, SummaryIndex: 0, Part: sse.SummaryPart{Type: "summary_text"},
		}})
		st.ReasoningPartAdded = true
	}

	// 发送 reasoning delta
	st.ReasoningBuf.WriteString(text)
	out = append(out, sse.Event{Name: "response.reasoning_summary_text.delta", Payload: sse.ResponsesReasoningTextDelta{
		Type: "response.reasoning_summary_text.delta", SequenceNumber: st.seqNext(), ItemID: st.ReasoningItemID,
		OutputIndex: st.ReasoningIndex, SummaryIndex: 0, Delta: text,
	}})
	return out
}

// emitTextDelta 维护 text block 的开启与增量输出。
func (st *chatToResponsesState) emitTextDelta(contentText string) []sse.Event {
	var out []sse.Event

	// 如果 reasoning 还在活跃状态，先关闭它
	if st.ReasoningActive {
		out = append(out, st.closeReasoningBlock()...)
	}

	// 开始 text block
	if !st.InTextBlock {
		st.InTextBlock = true
		outputIndex := st.textOutputIndex()
		st.CurrentMsgID = fmt.Sprintf("msg_%s_%d", st.ResponseID, outputIndex)

		// response.output_item.added for message
		item := map[string]interface{}{"id": st.CurrentMsgID, "type": "message", "status": "in_progress", "content": []interface{}{}, "role": "assistant"}
		out = append(out, sse.Event{Name: "response.output_item.added", Payload: sse.ResponsesOutputItemAdded{
			Type: "response.output_item.added", SequenceNumber: st.seqNext(), OutputIndex: outputIndex, Item: item,
		}})

		// response.content_part.added
		out = append(out, sse.Event{Name: "response.content_part.added", Payload: sse.ResponsesContentPartAdded{
			Type: "response.content_part.added", SequenceNumber: st.seqNext(), ItemID: st.CurrentMsgID,
			OutputIndex: outputIndex, ContentIndex: 0,
			Part: sse.OutputTextPart{Type: "output_text", Annotations: []interface{}{}, Logprobs: []interface{}{}},
		}})
	}

	// 发送 text delta
	st.TextBuf.WriteString(contentText)
	out = append(out, sse.Event{Name: "response.output_text.delta", Payload: sse.ResponsesTextDelta{
		Type: "response.output_text.delta", SequenceNumber: st.seqNext(), ItemID: st.CurrentMsgID,
		OutputIndex: st.textOutputIndex(), ContentIndex: 0, Delta: contentText, Logprobs: []interface{}{},
	}})
	return out
}

// closeForFinish 处理 finish_reason：记录终态并关闭所有打开的 blocks。
func (st *chatToResponsesState) closeForFinish(finishReason string) ([]sse.Event, error) {
	completion, err := contract.Finish("openai", finishReason)
	if err != nil {
		return nil, err
	}
	st.Completion = completion
	st.FinishPending = true

	var out []sse.Event
	if st.ReasoningActive {
		out = append(out, st.closeReasoningBlock()...)
	}
	if st.InTextBlock {
		out = append(out, st.closeTextBlock()...)
	}
	if st.InFuncBlock {
		out = append(out, st.closeFuncBlocks()...)
	}
	return out, nil
}

// collectUsage 解析 Chat chunk 的 usage 字段，兼容 OpenAI / Claude / Gemini 三种格式。
func (st *chatToResponsesState) collectUsage(usage gjson.Result) {
	if !usage.Exists() {
		return
	}
	st.UsageSeen = true

	// OpenAI 格式基础字段
	if v := usage.Get("prompt_tokens"); v.Exists() {
		st.InputTokens = v.Int()
	}
	if v := usage.Get("completion_tokens"); v.Exists() {
		st.OutputTokens = v.Int()
	}

	// OpenAI 格式详细字段
	if v := usage.Get("prompt_tokens_details.cached_tokens"); v.Exists() {
		st.CachedTokens = v.Int()
	}
	if v := usage.Get("completion_tokens_details.reasoning_tokens"); v.Exists() {
		st.ReasoningTokens = v.Int()
	}

	// Claude 格式基础字段（优先级高于 OpenAI）
	if v := usage.Get("input_tokens"); v.Exists() {
		st.InputTokens = v.Int()
	}
	if v := usage.Get("output_tokens"); v.Exists() {
		st.OutputTokens = v.Int()
	}

	// Claude 格式缓存字段
	if v := usage.Get("cache_read_input_tokens"); v.Exists() {
		st.CachedTokens = v.Int()
	}
	if v := usage.Get("cache_creation_input_tokens"); v.Exists() {
		st.CacheCreationTokens = v.Int()
	}
	if v := usage.Get("cache_creation_5m_input_tokens"); v.Exists() {
		st.CacheCreation5mTokens = v.Int()
	}
	if v := usage.Get("cache_creation_1h_input_tokens"); v.Exists() {
		st.CacheCreation1hTokens = v.Int()
	}

	// 设置缓存 TTL 标识
	st.CacheTTL = tokenusage.ClaudeCacheTTL(int(st.CacheCreation5mTokens), int(st.CacheCreation1hTokens))

	// Gemini 格式（自动去重）
	if v := usage.Get("promptTokenCount"); v.Exists() {
		promptTokens := v.Int()
		cachedTokens := usage.Get("cachedContentTokenCount").Int()
		// Gemini 的 promptTokenCount 已包含 cachedContentTokenCount，扣减口径
		// 收敛在 tokenusage.UncachedInputTokens。
		st.InputTokens = int64(tokenusage.UncachedInputTokens(int(promptTokens), int(cachedTokens)))
		st.CachedTokens = cachedTokens
	}
	// last-wins：thinking 模型的早期 chunk 只报 thoughtsTokenCount（没有
	// candidatesTokenCount），first-wins 会把 thoughts 锁在 0。
	if v := usage.Get("thoughtsTokenCount"); v.Exists() {
		st.ThoughtsTokens = v.Int()
		// 已计入 output_tokens；作为上游显式 reasoning 明细，优先于本地字符估算
		// （与 parseGeminiUsage、非流式路径同口径）。
		st.ReasoningTokens = st.ThoughtsTokens
	}
	if v := usage.Get("candidatesTokenCount"); v.Exists() {
		// candidatesTokenCount 不含 thoughtsTokenCount，合并口径收敛在
		// tokenusage.GeminiOutputTokens；Responses 语义下 output_tokens 含 reasoning，
		// 不加就把 thinking 模型的输出系统性低报。
		st.OutputTokens = int64(tokenusage.GeminiOutputTokens(int(v.Int()), int(st.ThoughtsTokens)))
	}
}
