package contract

import (
	"fmt"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
)

// Completion 保留停止原因，不能把截断或审核终止统一包装为成功。
type Completion struct {
	Status string
	Reason string
}

// StreamFinish 允许增量中缺省或暂未设置的结束原因，不把非字符串字段当作协议扩展。
func StreamFinish(protocol string, reason gjson.Result) (Completion, error) {
	if reason.Type != gjson.Null && reason.Type != gjson.String {
		return Completion{}, fmt.Errorf("%w：%s 结束原因必须是字符串", codec.ErrInvalidEvent, protocol)
	}
	return Finish(protocol, reason.Str)
}

func Finish(protocol, reason string) (Completion, error) {
	result := Completion{Status: "completed"}
	switch protocol {
	case "claude":
		switch reason {
		case "", "end_turn", "stop_sequence", "tool_use":
		case "max_tokens", "model_context_window_exceeded":
			result = Completion{"incomplete", "max_output_tokens"}
		case "refusal":
			result = Completion{"incomplete", "content_filter"}
		default:
			return Completion{}, fmt.Errorf("%w：Claude 停止原因无法转换: %q", codec.ErrResponseConversion, reason)
		}
	case "openai":
		switch reason {
		case "", "stop", "tool_calls", "function_call":
		case "length":
			result = Completion{"incomplete", "max_output_tokens"}
		case "content_filter":
			result = Completion{"incomplete", "content_filter"}
		default:
			return Completion{}, fmt.Errorf("%w：Chat 停止原因无法转换: %q", codec.ErrResponseConversion, reason)
		}
	case "gemini":
		switch reason {
		case "", "STOP":
		case "MAX_TOKENS":
			result = Completion{"incomplete", "max_output_tokens"}
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "MODEL_ARMOR":
			result = Completion{"incomplete", "content_filter"}
		default:
			return Completion{}, fmt.Errorf("%w：Gemini 停止原因无法转换: %q", codec.ErrResponseConversion, reason)
		}
	default:
		return Completion{}, fmt.Errorf("不支持的结束协议: %q", protocol)
	}
	return result, nil
}

func (c Completion) Apply(response map[string]interface{}) {
	response["status"] = c.Status
	if c.Reason != "" {
		response["incomplete_details"] = map[string]interface{}{"reason": c.Reason}
	}
}

func ResponsesCompletion(status, reason string) (Completion, error) {
	if status == "completed" {
		return Completion{Status: status}, nil
	}
	if status == "incomplete" && (reason == "max_output_tokens" || reason == "content_filter") {
		return Completion{Status: status, Reason: reason}, nil
	}
	if status == "incomplete" && reason != "" {
		return Completion{}, fmt.Errorf("%w：Responses 终态无法转换: status=%q reason=%q", codec.ErrResponseConversion, status, reason)
	}
	return Completion{}, fmt.Errorf("Responses 终态无法转换: status=%q reason=%q", status, reason)
}

// GeminiFinishReason 将统一终态映射回 Gemini finishReason；工具调用由调用方补充 STOP。
func (c Completion) GeminiFinishReason() string {
	switch c.Reason {
	case "max_output_tokens":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func (c Completion) ClaudeStopReason(hasTools bool) string {
	switch c.Reason {
	case "max_output_tokens":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	}
	if hasTools {
		return "tool_use"
	}
	return "end_turn"
}
