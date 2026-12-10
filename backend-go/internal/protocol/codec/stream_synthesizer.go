package codec

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// StreamSynthesizer 流式响应内容合成器
type StreamSynthesizer struct {
	serviceType        string
	synthesizedContent strings.Builder
	toolCalls          map[int]*synthToolCall
	parseFailed        bool
	maxBytes           int
	consumed           int
	truncated          bool

	// responses专用累积器
	responsesText map[int]*strings.Builder
}

type synthToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

// NewStreamSynthesizer 创建新的流合成器
func NewStreamSynthesizer(serviceType string, maxBytes int) *StreamSynthesizer {
	return &StreamSynthesizer{
		maxBytes:      maxBytes,
		serviceType:   serviceType,
		toolCalls:     make(map[int]*synthToolCall),
		responsesText: make(map[int]*strings.Builder),
	}
}

func (s *StreamSynthesizer) consume(bytes int) bool {
	if s.truncated || bytes > s.maxBytes-s.consumed {
		s.truncated = true
		return false
	}
	s.consumed += bytes
	return true
}

func (s *StreamSynthesizer) ProcessLine(line string) {
	if !s.consume(len(line)) {
		return
	}
	raw, ok := SSEDataJSON(strings.TrimSpace(line))
	if !ok {
		return
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		if !s.parseFailed {
			s.synthesizedContent.WriteString("\n[解析警告: 部分JSON解析失败，将显示原始文本内容]")
		}
		s.parseFailed = true
		return
	}
	s.parseFailed = false
	s.dispatchParsed(data)
}

// ProcessEventData 复用调用方已解析的 SSE JSON 对象。
func (s *StreamSynthesizer) ProcessEventData(rawBytes int, data map[string]any) {
	if data != nil && s.consume(rawBytes) {
		s.parseFailed = false
		s.dispatchParsed(data)
	}
}

func (s *StreamSynthesizer) dispatchParsed(data map[string]interface{}) {
	// 根据服务类型解析
	switch s.serviceType {
	case "gemini":
		s.processGemini(data)
	case "openai":
		s.processOpenAI(data)
	case "claude":
		s.processClaude(data)
	case "responses":
		s.processResponses(data)
	}
}

func synthIndex(data map[string]any, key string) int {
	index, _ := data[key].(float64)
	return int(index)
}

func (s *StreamSynthesizer) tool(index int) *synthToolCall {
	if s.toolCalls[index] == nil {
		s.toolCalls[index] = &synthToolCall{}
	}
	return s.toolCalls[index]
}

func (s *StreamSynthesizer) responseText(index int) *strings.Builder {
	if s.responsesText[index] == nil {
		s.responsesText[index] = &strings.Builder{}
	}
	return s.responsesText[index]
}

func (s *StreamSynthesizer) processResponses(data map[string]any) {
	index := synthIndex(data, "output_index")
	switch data["type"] {
	case "response.output_text.delta":
		if text, ok := StringField(data, "delta"); ok {
			s.responseText(index).WriteString(text)
		}
	case "response.output_text.done":
		out := s.responseText(index)
		if text, _ := StringField(data, "text"); text != "" {
			out.Reset()
			out.WriteString(text)
		}
	case "response.completed":
		response, _ := MapField(data, "response")
		output, _ := SliceField(response, "output")
		for index, raw := range output {
			item, _ := AsMap(raw)
			if item["type"] != "message" {
				continue
			}
			parts, _ := SliceField(item, "content")
			for _, rawPart := range parts {
				part, _ := AsMap(rawPart)
				if text, _ := StringField(part, "text"); part["type"] == "output_text" && text != "" {
					out := s.responseText(index)
					out.Reset()
					out.WriteString(text)
					break
				}
			}
		}
	case "response.output_item.added":
		item, _ := MapField(data, "item")
		if item["type"] == "function_call" {
			call := s.tool(index)
			assignNonempty(&call.ID, item, "id")
			assignNonempty(&call.Name, item, "name")
		}
	case "response.function_call_arguments.delta":
		call := s.tool(index)
		assignNonempty(&call.ID, data, "item_id")
		delta, _ := StringField(data, "delta")
		call.Arguments.WriteString(delta)
	case "response.function_call_arguments.done":
		call := s.tool(index)
		assignNonempty(&call.ID, data, "item_id")
		if args, _ := StringField(data, "arguments"); args != "" {
			call.Arguments.Reset()
			call.Arguments.WriteString(args)
		}
		assignNonempty(&call.Name, data, "name")
		item, _ := MapField(data, "item")
		assignNonempty(&call.Name, item, "name")
	}
}

func assignNonempty(dst *string, fields map[string]any, key string) {
	if value, _ := StringField(fields, key); value != "" {
		*dst = value
	}
}

func assignString(dst *string, fields map[string]any, key string) {
	if value, ok := StringField(fields, key); ok {
		*dst = value
	}
}

func firstSynthObject(data map[string]any, key string) map[string]any {
	items, _ := SliceField(data, key)
	if len(items) == 0 {
		return nil
	}
	item, _ := AsMap(items[0])
	return item
}

func (s *StreamSynthesizer) appendField(data map[string]any, key string) {
	text, _ := StringField(data, key)
	s.synthesizedContent.WriteString(text)
}

func (s *StreamSynthesizer) processGemini(data map[string]any) {
	content, _ := MapField(firstSynthObject(data, "candidates"), "content")
	parts, _ := SliceField(content, "parts")
	for _, raw := range parts {
		part, _ := AsMap(raw)
		s.appendField(part, "text")
		if call, ok := MapField(part, "functionCall"); ok {
			name, _ := StringField(call, "name")
			writeSynthTool(&s.synthesizedContent, name, string(MustMarshal(call["args"])))
		}
	}
}

func (s *StreamSynthesizer) processOpenAI(data map[string]any) {
	delta, _ := MapField(firstSynthObject(data, "choices"), "delta")
	s.appendField(delta, "content")
	calls, _ := SliceField(delta, "tool_calls")
	for _, raw := range calls {
		call, ok := AsMap(raw)
		if !ok {
			continue
		}
		acc := s.tool(synthIndex(call, "index"))
		assignString(&acc.ID, call, "id")
		function, _ := MapField(call, "function")
		assignString(&acc.Name, function, "name")
		args, _ := StringField(function, "arguments")
		acc.Arguments.WriteString(args)
	}
}

func (s *StreamSynthesizer) processClaude(data map[string]any) {
	switch data["type"] {
	case "message_start":
		message, _ := MapField(data, "message")
		content, _ := SliceField(message, "content")
		for _, raw := range content {
			part, _ := AsMap(raw)
			s.appendField(part, "text")
		}
	case "content_block_start":
		block, _ := MapField(data, "content_block")
		switch block["type"] {
		case "tool_use":
			call := s.tool(synthIndex(data, "index"))
			assignString(&call.ID, block, "id")
			assignString(&call.Name, block, "name")
		case "text":
			s.appendField(block, "text")
		}
	case "content_block_delta":
		delta, _ := MapField(data, "delta")
		switch delta["type"] {
		case "text_delta":
			s.appendField(delta, "text")
		case "input_json_delta":
			if args, ok := StringField(delta, "partial_json"); ok {
				s.tool(synthIndex(data, "index")).Arguments.WriteString(args)
			}
		}
	case "message_delta":
		delta, _ := MapField(data, "delta")
		s.appendField(delta, "text")
	}
}

func writeSynthTool(out *strings.Builder, name, args string) {
	out.WriteString("\nTool Call: ")
	out.WriteString(name)
	out.WriteByte('(')
	out.WriteString(args)
	out.WriteByte(')')
}

func (s *StreamSynthesizer) GetSynthesizedContent() string {
	content := s.synthesizedContent.String()
	if s.serviceType == "responses" && len(s.responsesText) > 0 {
		var text strings.Builder
		for _, index := range slices.Sorted(maps.Keys(s.responsesText)) {
			if value := s.responsesText[index].String(); value != "" {
				if text.Len() != 0 {
					text.WriteByte('\n')
				}
				text.WriteString(value)
			}
		}
		content = text.String()
	}
	if len(s.toolCalls) == 0 && !s.truncated {
		return content
	}

	var out strings.Builder
	out.WriteString(content)
	indices := slices.Sorted(maps.Keys(s.toolCalls))
	s.mergeSplitToolCalls(indices)
	for _, index := range indices {
		if tool := s.toolCalls[index]; tool != nil {
			writeAccumulatedTool(&out, index, tool)
		}
	}
	if s.truncated {
		out.WriteString("\n[日志已截断]")
	}
	return out.String()
}

func writeAccumulatedTool(out *strings.Builder, index int, tool *synthToolCall) {
	id, name, args := tool.ID, tool.Name, tool.Arguments.String()
	if id == "" {
		id = "tool_" + strconv.Itoa(index)
	}
	if name == "" {
		name = "unknown_function"
	}
	if args == "" {
		args = "{}"
	}
	var parsed any
	if err := json.Unmarshal([]byte(args), &parsed); err == nil {
		args = string(MustMarshal(parsed))
	}
	writeSynthTool(out, name, args)
	out.WriteString(" [ID: ")
	out.WriteString(id)
	out.WriteByte(']')
}

// 有些上游把工具名称与参数放入相邻块。仅合并身份一致、前块有名称
// 但无参数、后块只有参数的一对块。
func (s *StreamSynthesizer) mergeSplitToolCalls(indices []int) {
	for i := 1; i < len(indices); i++ {
		current, next := indices[i-1], indices[i]
		if next != current+1 {
			continue
		}
		left, right := s.toolCalls[current], s.toolCalls[next]
		a, b := left.Arguments.String(), right.Arguments.String()
		if left.Name == "" || (a != "" && a != "{}") || right.Name != "" || b == "" || b == "{}" {
			continue
		}
		if left.ID != "" && right.ID != "" && left.ID != right.ID {
			continue
		}
		left.Arguments.Reset()
		left.Arguments.WriteString(b)
		if left.ID == "" {
			left.ID = right.ID
		}
		delete(s.toolCalls, next)
		i++
	}
}

// IsParseFailed 检查解析是否失败
func (s *StreamSynthesizer) IsParseFailed() bool {
	return s.parseFailed
}

func (s *StreamSynthesizer) Truncated() bool { return s.truncated }
