// Responses → Messages 流式状态与事件分派，保留失败与容量错误契约。
package providers

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

type responsesToClaudeStreamState struct {
	responseID         string
	upstreamResponseID string
	messageStarted     bool
	blocks             claudeStreamBlocks
	stopReason         string
	model              string
	toolCalls          map[string]*contract.ToolCallBuffer
	toolCallOrder      []string
	emittedToolCalls   map[string]bool
	assistantText      strings.Builder
	deliveredParts     map[responsesPartKey]*strings.Builder
	itemIndexes        map[string]int
	indexItems         map[int]string
	completedOutput    []types.ResponsesItem
	completed          bool
	messageStopped     bool
	// Upstream Responses usage fields captured from response.completed / usage events.
	// Without these, request logs always show cacheReadTokens=0 for Claude entry.
	inputTokens              int
	inputTotalTokens         int // 扣减前的上游输入总量，只供观测，不下发客户端
	outputTokens             int
	cacheReadInputTokens     int
	cacheCreationInputTokens int

	// 失败后禁止补成功终态，只有上游明确发送的失败事件携带业务信封。
	failure error
}

func newResponsesToClaudeStreamState() *responsesToClaudeStreamState {
	return &responsesToClaudeStreamState{
		responseID:       fmt.Sprintf("msg_%s", uuid.New().String()),
		toolCalls:        make(map[string]*contract.ToolCallBuffer),
		emittedToolCalls: make(map[string]bool),
		deliveredParts:   make(map[responsesPartKey]*strings.Builder),
		itemIndexes:      make(map[string]int),
		indexItems:       make(map[int]string),
	}
}

func (s *responsesToClaudeStreamState) failValidation(err error) {
	cause := contract.ResponseValidationError(codec.ErrInvalidEvent, err)
	// 这里原本只向外返回失败消息，不能让上游扩展被调度层当作不支持的入站请求而返回 400。
	var unsupported *types.UnsupportedProtocolError
	if errors.As(err, &unsupported) {
		cause = fmt.Errorf("%w: %w", codec.ErrResponseConversion, unsupported.Err)
	}
	s.failure = &UpstreamStreamFailedError{Payload: err.Error(), cause: cause}
}

func (s *responsesToClaudeStreamState) processLine(line string) []string {
	if s.completed || s.failure != nil {
		return nil
	}
	if strings.HasPrefix(line, "event:") {
		return nil
	}
	data, isData := codec.SSEDataJSON(line)
	if !isData {
		return nil
	}
	root := gjson.Parse(data)
	if !root.IsObject() || !gjson.Valid(data) {
		s.failValidation(fmt.Errorf("上游 Responses SSE 数据不是有效 JSON 对象"))
		return nil
	}
	if err := contract.ResponseContentResult("responses", root); err != nil {
		s.failValidation(err)
		return nil
	}

	eventType := root.Get("type").String()

	// response.failed 的错误信封在 response.error 下（与顶层 error 事件不同形态）。
	// 不处理会让流尾 finish() 伪造 message_stop，客户端把失败当成功终止。
	// model at capacity 类容量错误转 RetrySameCandidateError 由上层同渠道重试。
	errNode := root.Get("error")
	if eventType == "response.failed" || eventType == "error" ||
		(errNode.Exists() && errNode.Type != gjson.Null) || root.Get("response.status").String() == "failed" {
		failedPayload := root.Get("response.error").Raw
		if failedPayload == "" {
			failedPayload = errNode.Raw
		}
		if failedPayload == "" {
			failedPayload = data
		}
		s.failure = NewUpstreamStreamFailedError(isStreamModelCapacity(failedPayload), failedPayload)
		return nil
	}

	s.captureUpstreamResponseID(root, eventType)
	s.captureResponsesUsage(root)
	s.rememberItemIndex(root)
	if s.failure != nil {
		return nil
	}
	out := s.ensureMessageStart(root)
	switch {
	case eventType == "response.refusal.delta":
		s.stopReason = "refusal"
		out = append(out, s.deliverPart(s.eventPartKey(root, "text"), root.Get("delta").String(), false, false)...)
	case strings.Contains(eventType, "output_text.delta"):
		out = append(out, s.deliverPart(s.eventPartKey(root, "text"), root.Get("delta").String(), false, false)...)
	case strings.Contains(eventType, "reasoning") && strings.Contains(eventType, "delta"):
		out = append(out, s.deliverPart(s.eventPartKey(root, "reasoning"), root.Get("delta").String(), true, false)...)
	case strings.Contains(eventType, "reasoning") && strings.Contains(eventType, "done"):
		if value := root.Get("text"); value.Exists() {
			out = append(out, s.deliverPart(s.eventPartKey(root, "reasoning"), value.String(), true, true)...)
		}
		out = append(out, s.closeReasoningBlock()...)
	case strings.Contains(eventType, "function_call_arguments.delta") || strings.Contains(eventType, "custom_tool_call_input.delta"):
		call := s.toolCall(responsesToolCallKey(root, root.Get("item")))
		call.SetIdentity(root.Get("call_id").String(), root.Get("name").String())
		call.Arguments.WriteString(root.Get("delta").String())
	case strings.Contains(eventType, "response.output_item.added"), strings.Contains(eventType, "response.output_item.done"),
		strings.Contains(eventType, "function_call_arguments.done"):
		item := root.Get("item")
		if kind := item.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" || kind == "" {
			key := responsesToolCallKey(root, item)
			call := s.captureToolCall(root, item, key)
			if kind != "" && strings.Contains(eventType, "response.output_item.done") {
				out = append(out, s.emitToolUse(root, item, key, call)...)
			}
		}
	case eventType == "response.completed" || eventType == "response.incomplete":
		completion, err := contract.ResponsesCompletion(strings.TrimPrefix(eventType, "response."), root.Get("response.incomplete_details.reason").Str)
		if err != nil {
			s.failValidation(err)
			return nil
		}
		s.completed = true
		out = append(out, s.emitCompletedOutput(root)...)
		if s.failure != nil {
			return nil
		}
		if s.stopReason != "refusal" {
			s.stopReason = completion.ClaudeStopReason(len(s.emittedToolCalls) > 0)
		}
		out = append(out, s.closeReasoningBlock()...)
		out = append(out, s.closeTextBlock()...)
		out = append(out, s.emitMessageDelta()...)
	default:
		if text := root.Get("delta").String(); text != "" && strings.Contains(eventType, "text") {
			out = append(out, s.emitTextDelta(text)...)
		}
	}
	return out
}

func (s *responsesToClaudeStreamState) finish() []string {
	if s.failure != nil || !s.completed || s.messageStopped {
		// 错误流：不伪造成功终止（message_delta/message_stop 由错误路径统一处理）。
		return nil
	}
	s.messageStopped = true
	out := []string{}
	out = append(out, s.closeReasoningBlock()...)
	out = append(out, s.closeTextBlock()...)
	if s.messageStarted {
		if s.stopReason == "" {
			s.stopReason = "end_turn"
			out = append(out, s.emitMessageDelta()...)
		}
		out = append(out, sse.ClaudeStop())
	}
	return out
}

// 流内错误与 HTTP 错误共用判据，不能仅凭错误消息授予同候选重试。
func isStreamModelCapacity(payload string) bool {
	return upstreamreq.IsUpstreamModelCapacityErrorBody([]byte(payload))
}

// UpstreamStreamFailedError 表示上游流内失败，包括错误事件和正常结束却仅有思考的无效回复。
// Capacity=true 时是 model at capacity
// 类容量错误，调用方（proxycore）可按同候选重试处理；否则是真实上游失败。
type UpstreamStreamFailedError struct {
	Capacity bool
	Payload  string
	cause    error
}

func (e *UpstreamStreamFailedError) Unwrap() error { return e.cause }

func (e *UpstreamStreamFailedError) Error() string {
	if e.Capacity {
		return "upstream stream failed: model at capacity"
	}
	if e.Payload != "" {
		// 错误消息会进入日志与响应处理日志，回显时截断；Payload 保留完整正文供分类使用。
		return "upstream stream failed: " + utils.TruncateErrorPayload(e.Payload)
	}
	return "upstream stream failed"
}

// NewUpstreamStreamFailedError 只给上游实际发送的失败事件附上信封，不把本地校验消息当成上游业务码。
func NewUpstreamStreamFailedError(capacity bool, payload string) error {
	return &UpstreamStreamFailedError{Capacity: capacity, Payload: payload, cause: &codec.StreamEventError{Payload: payload}}
}

// IsUpstreamStreamFailed 判断 err 是否为流内失败错误（供上层分类）。
func IsUpstreamStreamFailed(err error) (*UpstreamStreamFailedError, bool) {
	var target *UpstreamStreamFailedError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
