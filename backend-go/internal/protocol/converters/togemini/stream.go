package togemini

import (
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

// Stream 只处理协议事件，不持有 HTTP、取消或安全管线状态。
// Feed 返回内容和用量，Final 在调用方完成安全交付后提供唯一终态。
type Stream struct {
	protocol      string
	tools         StreamTools
	responses     *responsesStreamState
	firstUsageRaw string
	usageFields   map[string]json.RawMessage
	usage         *types.Usage
	stopReason    string
	messageSeen   bool
	terminated    bool
}

func NewStream(protocol string) (*Stream, error) {
	if protocol != "claude" && protocol != "openai" && protocol != "responses" {
		return nil, fmt.Errorf("Gemini 流式转换不支持上游 %q", protocol)
	}
	return &Stream{protocol: protocol}, nil
}

func (s *Stream) Feed(payload []byte) ([]types.GeminiStreamChunk, error) {
	if s.terminated {
		return nil, fmt.Errorf("上游流已结束，不能继续转换事件")
	}
	if string(payload) == codec.SSEDoneMarker {
		if s.protocol != "openai" {
			return nil, fmt.Errorf("%w：%s 流缺少完成事件", codec.ErrStreamIncomplete, s.protocol)
		}
		s.terminated = true
		return nil, nil
	}
	if !gjson.ValidBytes(payload) {
		return nil, fmt.Errorf("%w：上游 SSE 数据不是有效 JSON 对象", codec.ErrInvalidEvent)
	}
	root := gjson.ParseBytes(payload)
	if root.Type == gjson.Null {
		return nil, fmt.Errorf("%w：上游 SSE 数据不能为 null", codec.ErrInvalidEvent)
	}
	if !root.IsObject() {
		return nil, fmt.Errorf("%w：上游 SSE 数据不是有效 JSON 对象", codec.ErrInvalidEvent)
	}
	if errField := root.Get("error"); (errField.Exists() && errField.Type != gjson.Null) || root.Get("type").Str == "error" {
		return nil, codec.FailedEvent("上游流返回错误: ", string(payload))
	}
	switch s.protocol {
	case "claude":
		return s.feedClaude(root)
	case "responses":
		return s.feedResponses(root, payload)
	default:
		return s.feedChat(root)
	}
}

func (s *Stream) Completed() bool {
	if s.protocol == "claude" || s.protocol == "responses" {
		return s.terminated
	}
	return s.stopReason != "" || (s.terminated && s.messageSeen)
}

// Terminated 标记无需再读的事件；Chat finish_reason 之后仍要读取 usage 尾包。
func (s *Stream) Terminated() bool    { return s.terminated }
func (s *Stream) Usage() *types.Usage { return s.usage }

func (s *Stream) Final() (types.GeminiStreamChunk, error) {
	if !s.Completed() {
		return types.GeminiStreamChunk{}, fmt.Errorf("上游流缺少完成事件: %w", codec.ErrStreamIncomplete)
	}
	if err := s.tools.CheckComplete(); err != nil {
		return types.GeminiStreamChunk{}, err
	}
	reason := s.stopReason
	if reason == "" {
		// message_stop / 有效消息后的 [DONE] 已确认完成。
		reason = "STOP"
	}
	return types.GeminiStreamChunk{Candidates: []types.GeminiCandidate{{FinishReason: reason}}}, nil
}

func contentChunk(parts []types.GeminiPart) types.GeminiStreamChunk {
	return types.GeminiStreamChunk{Candidates: []types.GeminiCandidate{{Content: &types.GeminiContent{Role: "model", Parts: parts}}}}
}

func appendUsageChunk(chunks []types.GeminiStreamChunk, usage *types.GeminiUsageMetadata) []types.GeminiStreamChunk {
	if usage != nil {
		chunks = append(chunks, types.GeminiStreamChunk{UsageMetadata: usage})
	}
	return chunks
}

func appendContentChunk(chunks []types.GeminiStreamChunk, parts []types.GeminiPart) []types.GeminiStreamChunk {
	if len(parts) > 0 {
		chunks = append(chunks, contentChunk(parts))
	}
	return chunks
}

func (s *Stream) updateUsage(raw gjson.Result) (*types.GeminiUsageMetadata, error) {
	if !raw.Exists() || raw.Type == gjson.Null {
		return nil, nil
	}
	if !raw.IsObject() {
		return nil, fmt.Errorf("%w：上游 usage 必须是对象", codec.ErrInvalidEvent)
	}
	// 单次 usage 块（Chat/Responses 常见路径）直接解析原始片段，避免 map 构建与二次编码。
	if s.usageFields == nil && s.firstUsageRaw == "" {
		usage, err := tokenusage.ParseJSONUsage([]byte(raw.Raw))
		if err != nil {
			return nil, fmt.Errorf("%w：解析 usage 失败: %w", codec.ErrInvalidEvent, err)
		}
		s.firstUsageRaw = raw.Raw
		s.usage = usage
		return geminiUsage(s.usage), nil
	}
	if s.usageFields == nil {
		s.usageFields = make(map[string]json.RawMessage, 8)
		gjson.Parse(s.firstUsageRaw).ForEach(func(key, value gjson.Result) bool {
			s.usageFields[key.String()] = json.RawMessage(value.Raw)
			return true
		})
	}
	// Claude message_delta 只携带变更的用量字段，保留 message_start 的输入和缓存量。
	raw.ForEach(func(key, value gjson.Result) bool {
		s.usageFields[key.String()] = json.RawMessage(value.Raw)
		return true
	})
	encoded, err := json.Marshal(s.usageFields)
	if err != nil {
		return nil, err
	}
	s.usage, err = tokenusage.ParseJSONUsage(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w：解析 usage 失败: %w", codec.ErrInvalidEvent, err)
	}
	return geminiUsage(s.usage), nil
}
