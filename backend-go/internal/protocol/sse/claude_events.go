package sse

type claudeMessageStart struct {
	Type    string        `json:"type"`
	Message claudeMessage `json:"message"`
}

type claudeMessage struct {
	ID           string         `json:"id"`
	Type         string         `json:"type"`
	Role         string         `json:"role"`
	Content      []any          `json:"content"`
	Model        string         `json:"model"`
	StopReason   any            `json:"stop_reason"`
	StopSequence any            `json:"stop_sequence"`
	Usage        map[string]any `json:"usage"`
}

type claudeContentBlockStart struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock any    `json:"content_block"`
}

type claudeContentBlockDelta struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
	Delta any    `json:"delta"`
}

type claudeContentBlockStop struct {
	Type  string `json:"type"`
	Index int    `json:"index"`
}

type claudeMessageDelta struct {
	Type  string          `json:"type"`
	Delta claudeStopDelta `json:"delta"`
	Usage map[string]any  `json:"usage"`
}

type claudeStopDelta struct {
	StopReason   string `json:"stop_reason"`
	StopSequence any    `json:"stop_sequence"`
}

type claudeMessageStop struct {
	Type string `json:"type"`
}

type claudeTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type claudeThinkingBlock struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type claudeToolUseBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input"`
}

type claudeTextDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type claudeThinkingDelta struct {
	Type     string `json:"type"`
	Thinking string `json:"thinking"`
}

type claudeInputJSONDelta struct {
	Type        string `json:"type"`
	PartialJSON string `json:"partial_json"`
}

func ClaudeStart(id, model string, usage map[string]any) string {
	const name = "message_start"
	return Event{Name: name, Payload: claudeMessageStart{Type: name, Message: claudeMessage{
		ID: id, Type: "message", Role: "assistant", Content: []any{}, Model: model, Usage: usage,
	}}}.Encode()
}

func ClaudeFinish(reason string, usage map[string]any) string {
	const name = "message_delta"
	return Event{Name: name, Payload: claudeMessageDelta{Type: name, Delta: claudeStopDelta{StopReason: reason}, Usage: usage}}.Encode()
}

func ClaudeStop() string {
	const name = "message_stop"
	return Event{Name: name, Payload: claudeMessageStop{Type: name}}.Encode()
}

func claudeBlockStart(index int, block any) string {
	const name = "content_block_start"
	return Event{Name: name, Payload: claudeContentBlockStart{Type: name, Index: index, ContentBlock: block}}.Encode()
}

func ClaudeTextStart(index int) string {
	return claudeBlockStart(index, claudeTextBlock{Type: "text"})
}

func ClaudeThinkingStart(index int) string {
	return claudeBlockStart(index, claudeThinkingBlock{Type: "thinking"})
}

func ClaudeToolStart(index int, id, name string) string {
	return claudeBlockStart(index, claudeToolUseBlock{Type: "tool_use", ID: id, Name: name, Input: map[string]any{}})
}

func claudeBlockDelta(index int, delta any) string {
	const name = "content_block_delta"
	return Event{Name: name, Payload: claudeContentBlockDelta{Type: name, Index: index, Delta: delta}}.Encode()
}

func ClaudeText(index int, text string) string {
	return claudeBlockDelta(index, claudeTextDelta{Type: "text_delta", Text: text})
}

func ClaudeThinking(index int, text string) string {
	return claudeBlockDelta(index, claudeThinkingDelta{Type: "thinking_delta", Thinking: text})
}

func ClaudeToolInput(index int, inputJSON string) string {
	return claudeBlockDelta(index, claudeInputJSONDelta{Type: "input_json_delta", PartialJSON: inputJSON})
}

func ClaudeBlockStop(index int) string {
	const name = "content_block_stop"
	return Event{Name: name, Payload: claudeContentBlockStop{Type: name, Index: index}}.Encode()
}
