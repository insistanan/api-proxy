package codec

import (
	"errors"

	"insistanan/api-proxy/internal/infra/utils"
)

// 协议层标记失败位置；保留底层读取错误，供调用方单独判断交付和重试。
var (
	ErrStreamIncomplete   = errors.New("上游流在完成事件前结束")
	ErrTruncatedEvent     = errors.New("上游 SSE 事件未接收完整，JSON 数据被截断")
	ErrInvalidEvent       = errors.New("上游 SSE 事件无效")
	ErrResponseLimit      = errors.New("上游响应超过大小限制")
	ErrResponseDecode     = errors.New("解码上游响应失败")
	ErrResponseRead       = errors.New("读取上游响应失败")
	ErrUnexpectedFormat   = errors.New("上游响应格式不符")
	ErrInvalidResponse    = errors.New("上游响应数据无效")
	ErrResponseConversion = errors.New("转换上游响应失败")
	ErrEmptyResponse      = errors.New("上游返回空回复")
	ErrIncompleteResponse = errors.New("上游回复未完成")
	ErrModelCapacity      = errors.New("upstream model is at capacity")
)

// ResponseEnvelopeError 保留非流式错误信封供分类，不改变对外错误和重试决策。
type ResponseEnvelopeError struct {
	Payload []byte
	Err     error
}

func (e *ResponseEnvelopeError) Error() string { return e.Err.Error() }
func (e *ResponseEnvelopeError) Unwrap() error { return e.Err }

// StreamEventError 只标记上游明确报告的失败，不授予重试许可。
// Payload 用于识别结构化错误码，不能把完整事件直接写进日志或下游错误消息。
type StreamEventError struct {
	Payload string
	Err     error
}

// FailedEvent 保留不同入口的错误前缀，展示时只输出有限长度的正文。
func FailedEvent(prefix, payload string) error {
	return &StreamEventError{Payload: payload, Err: errors.New(prefix + utils.TruncateErrorPayload(payload))}
}

func (e *StreamEventError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "upstream stream failed: " + utils.TruncateErrorPayload(e.Payload)
}

func (e *StreamEventError) Unwrap() error { return e.Err }
