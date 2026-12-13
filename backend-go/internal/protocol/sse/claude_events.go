package sse

import (
	"strconv"

	"insistanan/api-proxy/internal/protocol/codec"
)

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

type claudeMessageDelta struct {
	Type  string          `json:"type"`
	Delta claudeStopDelta `json:"delta"`
	Usage map[string]any  `json:"usage"`
}

type claudeStopDelta struct {
	StopReason   string `json:"stop_reason"`
	StopSequence any    `json:"stop_sequence"`
}

const claudeStopWire = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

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
	return claudeStopWire
}

func ClaudeTextStart(index int) string {
	var stack [128]byte
	buf := append(stack[:0], "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":"...)
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, ",\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"...)
	return string(buf)
}

func ClaudeThinkingStart(index int) string {
	var stack [128]byte
	buf := append(stack[:0], "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":"...)
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, ",\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n"...)
	return string(buf)
}

func ClaudeToolStart(index int, id, name string) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(id) + len(name) + 140; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":"...)
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, ",\"content_block\":{\"type\":\"tool_use\",\"id\":"...)
	buf = codec.AppendJSONString(buf, id)
	buf = append(buf, ",\"name\":"...)
	buf = codec.AppendJSONString(buf, name)
	buf = append(buf, ",\"input\":{}}}\n\n"...)
	return string(buf)
}

func ClaudeText(index int, text string) string {
	return encodeClaudeSimpleDelta(index, "text_delta", "text", text)
}

func ClaudeThinking(index int, text string) string {
	return encodeClaudeSimpleDelta(index, "thinking_delta", "thinking", text)
}

func ClaudeToolInput(index int, inputJSON string) string {
	return encodeClaudeSimpleDelta(index, "input_json_delta", "partial_json", inputJSON)
}

func encodeClaudeSimpleDelta(index int, deltaType, field, value string) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(deltaType) + len(field) + len(value) + 112; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":"...)
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, ",\"delta\":{\"type\":\""...)
	buf = append(buf, deltaType...)
	buf = append(buf, "\",\""...)
	buf = append(buf, field...)
	buf = append(buf, "\":"...)
	buf = codec.AppendJSONString(buf, value)
	buf = append(buf, "}}\n\n"...)
	return string(buf)
}

func ClaudeBlockStop(index int) string {
	var stack [96]byte
	buf := append(stack[:0], "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":"...)
	buf = strconv.AppendInt(buf, int64(index), 10)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}
