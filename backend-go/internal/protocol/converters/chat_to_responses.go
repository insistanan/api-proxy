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
)

// chatToResponsesState 流式转换状态
type chatToResponsesState struct {
	Completion    contract.Completion
	Err           error
	Candidate     *int
	events        responsesEvents
	ResponseID    string
	CreatedAt     int64
	CurrentMsgID  string
	InTextBlock   bool
	InFuncBlock   bool
	Tools         map[int]*chatStreamTool
	FinishedTools []any
	TextBuf       strings.Builder
	// reasoning state
	ReasoningActive    bool
	ReasoningItemID    string
	ReasoningBuf       strings.Builder
	ReasoningPartAdded bool
	usage              chatResponseUsage
	// 首次消息标记
	FirstChunk    bool
	FinishPending bool
	Completed     bool
	Failed        bool
	CustomTools   map[string]customToolSpec
}

func newChatToResponsesState() *chatToResponsesState {
	return &chatToResponsesState{
		Tools:      make(map[int]*chatStreamTool),
		events:     responsesEvents{richParts: true},
		FirstChunk: true,
		Completion: contract.Completion{Status: "completed"},
	}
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

	if !gjson.ValidBytes(rawJSON) {
		st.Err = fmt.Errorf("%w：Chat SSE 必须是有效 JSON 对象", codec.ErrInvalidEvent)
		return nil
	}
	root := gjson.ParseBytes(rawJSON)
	if !root.IsObject() {
		st.Err = fmt.Errorf("%w：Chat SSE 必须是有效 JSON 对象", codec.ErrInvalidEvent)
		return nil
	}
	return sse.EncodeAll(st.applyChatChunk(root, originalRequestRawJSON, toolContexts...))
}

func convertOpenAIChatDoneToResponses(originalRequestRawJSON []byte, param *any) ([]string, error) {
	if *param == nil {
		*param = newChatToResponsesState()
	}
	st := (*param).(*chatToResponsesState)
	if st.Completed || st.Failed || st.Err != nil {
		return nil, st.Err
	}
	out := sse.EncodeAll(st.generateCompletedEvents(originalRequestRawJSON))
	return out, st.Err
}

func convertOpenAIChatRootToResponses(originalRequestRawJSON []byte, root gjson.Result, param *any, toolContexts ...*ResponseToolContext) ([]string, error) {
	if *param == nil {
		*param = newChatToResponsesState()
	}
	st := (*param).(*chatToResponsesState)
	if st.Completed || st.Failed || st.Err != nil {
		return nil, st.Err
	}
	out := sse.EncodeAll(st.applyChatChunk(root, originalRequestRawJSON, toolContexts...))
	if st.Err != nil {
		return nil, st.Err
	}
	return out, nil
}

// applyChatChunk 处理单个 Chat chunk，展开为 Responses 事件序列。
func (st *chatToResponsesState) applyChatChunk(root gjson.Result, originalRequestRawJSON []byte, toolContexts ...*ResponseToolContext) []sse.Event {
	// 上游错误 chunk（带 error 字段、无 choices）：转成 response.failed 交给
	// 交付层识别该类型并终止流，保留上游错误语义。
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
	choiceCount := 0
	var firstChoice gjson.Result
	choices.ForEach(func(_, choice gjson.Result) bool {
		choiceCount++
		if choiceCount == 1 {
			firstChoice = choice
			return true
		}
		return false
	})
	if choiceCount > 1 {
		st.Err = fmt.Errorf("chat → Responses 不支持多个候选")
		return nil
	}
	if choiceCount == 1 {
		events := st.applyChoice(firstChoice)
		if events == nil && st.Err != nil {
			return nil
		}
		out = append(out, events...)
	}

	// 处理 usage（完整支持多格式详细字段，参考 claude-code-hub）
	st.usage.apply(root.Get("usage"), false)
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
	finishReason := choice.Get("finish_reason")
	if finishReason.Type == gjson.Null || finishReason.Type == gjson.String && (finishReason.Str == "" || finishReason.Str == "null" || finishReason.Str == "none") {
		return out
	}
	events, err := st.closeForFinish(finishReason)
	if err != nil {
		st.Err = err
		return nil
	}
	return append(out, events...)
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
		st.events.lifecycle("response.created", createdEnvelope),
		st.events.lifecycle("response.in_progress", inProgressEnvelope),
	}
}

// emitFailedEvent 把上游错误 chunk 转为 response.failed。
func (st *chatToResponsesState) emitFailedEvent(errObj gjson.Result) []sse.Event {
	st.Failed = true
	envelope := map[string]interface{}{
		"id": st.ResponseID, "object": "response", "created_at": st.CreatedAt,
		"status": "failed", "error": json.RawMessage(errObj.Raw),
	}
	return []sse.Event{st.events.lifecycle("response.failed", envelope)}
}

// textOutputIndex 计算 message 块的 output_index：有 reasoning 前缀则为 1，否则为 0。
func (st *chatToResponsesState) textOutputIndex() int {
	if st.ReasoningPartAdded {
		return 1
	}
	return 0
}

func (st *chatToResponsesState) emitReasoningDelta(text string) []sse.Event {
	var out []sse.Event
	if !st.ReasoningActive {
		st.ReasoningActive, st.ReasoningPartAdded = true, true
		st.ReasoningBuf.Reset()
		st.ReasoningItemID = fmt.Sprintf("rs_%s_0", st.ResponseID)
		out = st.events.openReasoning(0, st.ReasoningItemID)
	}
	st.ReasoningBuf.WriteString(text)
	return append(out, st.events.reasoningDelta(0, st.ReasoningItemID, text))
}

func (st *chatToResponsesState) emitTextDelta(text string) []sse.Event {
	out := st.closeReasoningBlock()
	index := st.textOutputIndex()
	if !st.InTextBlock {
		st.InTextBlock = true
		st.CurrentMsgID = fmt.Sprintf("msg_%s_%d", st.ResponseID, index)
		out = append(out, st.events.openText(index, st.CurrentMsgID)...)
	}
	st.TextBuf.WriteString(text)
	return append(out, st.events.textDelta(index, st.CurrentMsgID, text))
}

// closeForFinish 处理 finish_reason：记录终态并关闭所有打开的 blocks。
func (st *chatToResponsesState) closeForFinish(finishReason gjson.Result) ([]sse.Event, error) {
	completion, err := contract.StreamFinish("openai", finishReason)
	if err != nil {
		return nil, err
	}
	st.Completion = completion
	st.FinishPending = true

	return st.closeBlocks(), nil
}
