// Claude（Anthropic Messages）SSE 事件的类型化载荷。各上游协议 → Claude
// Messages 的流式转换共用这组类型；payload.type 与 SSE 事件名同值是协议约定，
// 由调用方同时填写两处。
package sse

// ClaudeMessageStart 是 message_start 的载荷。
type ClaudeMessageStart struct {
	Type    string        `json:"type"`
	Message ClaudeMessage `json:"message"`
}

// ClaudeMessage 是 message_start 携带的消息信封。usage 的字段集合因上游而异
// （是否带 cache_* 明细），保持 map 由调用方组装。
type ClaudeMessage struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Content      []any          `json:"content"`
	Model        string         `json:"model"`
	StopReason   any            `json:"stop_reason"`
	StopSequence any            `json:"stop_sequence"`
	Usage        map[string]any `json:"usage"`
}

// ClaudeContentBlockStart / ClaudeContentBlockDelta / ClaudeContentBlockStop
// 是内容块生命周期事件。block 与 delta 的形态因条目类型而异（见下方变体）。
type ClaudeContentBlockStart struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock any    `json:"content_block"`
}

type ClaudeContentBlockDelta struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta any    `json:"delta"`
}

type ClaudeContentBlockStop struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
}

// ClaudeMessageDelta 是 message_delta 的载荷：stop_reason 与最终 usage。
type ClaudeMessageDelta struct {
	Type  string          `json:"type"`
	Delta ClaudeStopDelta `json:"delta"`
	Usage map[string]any  `json:"usage"`
}

// ClaudeStopDelta 是 message_delta 内的终止状态（stop_sequence 恒为 null）。
type ClaudeStopDelta struct {
	StopReason   string `json:"stop_reason"`
	StopSequence any    `json:"stop_sequence"`
}

// ClaudeMessageStop 是 message_stop 的载荷。
type ClaudeMessageStop struct {
	Type string `json:"type"`
}

// --- content_block 变体 ---

// ClaudeTextBlock / ClaudeThinkingBlock / ClaudeToolUseBlock 是
// content_block_start 携带的三种块。
type ClaudeTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ClaudeThinkingBlock struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type ClaudeToolUseBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input"`
}

// ClaudeTextDelta / ClaudeThinkingDelta / ClaudeInputJSONDelta 是
// content_block_delta 携带的三种增量。
type ClaudeTextDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ClaudeThinkingDelta struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type ClaudeInputJSONDelta struct {
	Type        string `json:"type"`
	PartialJSON string `json:"partial_json"`
}
