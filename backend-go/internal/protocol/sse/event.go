// Package sse 提供结构化的 SSE 事件中间表示：转换器与 provider 产出带类型的
// Event（SSE 名称 + 载荷），统一在此编码为线上格式，替代各处手工拼接
// "event: ...\ndata: ...\n\n" 字符串与 sjson 模板。协议差异留在载荷类型上，
// 编码细节只有这一处。
package sse

import (
	"encoding/json"
	"fmt"
	"mime"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

// IsEventStreamContentType 判断 Content-Type 是否表示 text/event-stream（SSE）。
func IsEventStreamContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

// Event 是一个结构化 SSE 事件。Payload 为类型化结构体（见 responses_events.go）
// 或 map[string]any（字段集合动态的信封），由 Encode 统一编码。
type Event struct {
	Name    string
	Payload any
}

// Encode 编码为 SSE 线上格式（含尾部空行）。高频流式 delta 载荷走零反射直写，
// 其余载荷走 json.Marshal；Marshal 失败属于代码缺陷，显式 panic 终止。
func (e Event) Encode() string {
	switch p := e.Payload.(type) {
	case ResponsesTextDelta:
		if len(p.Logprobs) == 0 {
			return encodeResponsesTextDelta(e.Name, p)
		}
	case ResponsesTextDone:
		if len(p.Logprobs) == 0 {
			return encodeResponsesTextDone(e.Name, p)
		}
	case ResponsesReasoningTextDelta:
		return encodeResponsesReasoningTextDelta(e.Name, p)
	case ResponsesReasoningTextDone:
		return encodeResponsesReasoningTextDone(e.Name, p)
	case ResponsesFunctionCallArgsDelta:
		return encodeResponsesFunctionCallArgsDelta(e.Name, p)
	case ResponsesFunctionCallArgsDone:
		return encodeResponsesFunctionCallArgsDone(e.Name, p)
	}
	data, err := json.Marshal(e.Payload)
	if err != nil {
		panic(fmt.Sprintf("SSE 事件 %s 载荷编码失败: %v", e.Name, err))
	}
	var stack [256]byte
	buf := stack[:0]
	if need := len(e.Name) + len(data) + 18; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, e.Name...)
	buf = append(buf, "\ndata: "...)
	buf = append(buf, data...)
	buf = append(buf, "\n\n"...)
	return string(buf)
}

func encodeResponsesTextDelta(name string, p ResponsesTextDelta) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Delta) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"content_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.ContentIndex), 10)
	buf = append(buf, ",\"delta\":"...)
	buf = codec.AppendJSONString(buf, p.Delta)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

func encodeResponsesTextDone(name string, p ResponsesTextDone) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Text) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"content_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.ContentIndex), 10)
	buf = append(buf, ",\"text\":"...)
	buf = codec.AppendJSONString(buf, p.Text)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

func encodeResponsesReasoningTextDelta(name string, p ResponsesReasoningTextDelta) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Delta) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"summary_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.SummaryIndex), 10)
	buf = append(buf, ",\"delta\":"...)
	buf = codec.AppendJSONString(buf, p.Delta)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

func encodeResponsesReasoningTextDone(name string, p ResponsesReasoningTextDone) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Text) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"summary_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.SummaryIndex), 10)
	buf = append(buf, ",\"text\":"...)
	buf = codec.AppendJSONString(buf, p.Text)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

func encodeResponsesFunctionCallArgsDelta(name string, p ResponsesFunctionCallArgsDelta) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Delta) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"delta\":"...)
	buf = codec.AppendJSONString(buf, p.Delta)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

func encodeResponsesFunctionCallArgsDone(name string, p ResponsesFunctionCallArgsDone) string {
	var stack [256]byte
	buf := stack[:0]
	if need := len(name) + len(p.Type) + len(p.ItemID) + len(p.Name) + len(p.Arguments) + 128; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, "event: "...)
	buf = append(buf, name...)
	buf = append(buf, "\ndata: {\"type\":"...)
	buf = codec.AppendJSONString(buf, p.Type)
	buf = append(buf, ",\"sequence_number\":"...)
	buf = strconv.AppendInt(buf, int64(p.SequenceNumber), 10)
	buf = append(buf, ",\"item_id\":"...)
	buf = codec.AppendJSONString(buf, p.ItemID)
	if p.Name != "" {
		buf = append(buf, ",\"name\":"...)
		buf = codec.AppendJSONString(buf, p.Name)
	}
	buf = append(buf, ",\"output_index\":"...)
	buf = strconv.AppendInt(buf, int64(p.OutputIndex), 10)
	buf = append(buf, ",\"arguments\":"...)
	buf = codec.AppendJSONString(buf, p.Arguments)
	buf = append(buf, "}\n\n"...)
	return string(buf)
}

// EncodeAll 批量编码事件序列；输入为空时返回 nil。
func EncodeAll(events []Event) []string {
	if len(events) == 0 {
		return nil
	}
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Encode())
	}
	return out
}
