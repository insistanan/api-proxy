package modelcatalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type testObject map[string]any

func testObj(v any) testObject { value, _ := v.(map[string]any); return value }
func testText(v any) string    { value, _ := v.(string); return value }
func testList(v any) []any     { value, _ := v.([]any); return value }
func testFirst(v any) testObject {
	items := testList(v)
	if len(items) == 0 {
		return nil
	}
	return testObj(items[0])
}

type QuickTestWriter struct {
	header                         http.Header
	status                         int
	protocol                       string
	input                          QuickTestInput
	started, firstText, lastUpdate time.Time
	raw                            bytes.Buffer
	buffer, data                   string
	result                         QuickTestResult
	calls                          map[string]QuickTestCall
	complete, messageStop          bool
	err                            error
	progress                       func(QuickTestResult)
}

func NewQuickTestWriter(protocol string, input QuickTestInput, progress func(QuickTestResult)) *QuickTestWriter {
	return &QuickTestWriter{header: make(http.Header), protocol: protocol, input: input, started: time.Now(),
		result: QuickTestResult{Kind: input.Kind, Status: "running", Telemetry: &TestTelemetry{}}, calls: make(map[string]QuickTestCall), progress: progress}
}
func (w *QuickTestWriter) Header() http.Header { return w.header }
func (w *QuickTestWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *QuickTestWriter) Flush() {}
func (w *QuickTestWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.raw.Len()+len(data) > 16<<20 {
		w.err = fmt.Errorf("测试响应超过 16 MiB")
		return 0, w.err
	}
	if w.err != nil {
		return 0, w.err
	}
	if _, err := w.raw.Write(data); err != nil {
		w.err = err
		return 0, err
	}
	if !strings.Contains(w.header.Get("Content-Type"), "text/event-stream") {
		return len(data), nil
	}
	w.buffer += string(data)
	for {
		line, rest, found := strings.Cut(w.buffer, "\n")
		if !found {
			break
		}
		w.buffer = rest
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if w.data != "" {
				w.err = w.consume(strings.TrimSuffix(w.data, "\n"))
				w.data = ""
			}
		} else if strings.HasPrefix(line, "data:") {
			w.data += strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ") + "\n"
		}
		if w.err != nil {
			return 0, w.err
		}
	}
	if time.Since(w.lastUpdate) > 250*time.Millisecond && w.progress != nil {
		w.progress(w.snapshot())
		w.lastUpdate = time.Now()
	}
	return len(data), nil
}

func (w *QuickTestWriter) snapshot() QuickTestResult {
	result := w.result
	result.Calls = make([]QuickTestCall, 0, len(w.calls))
	for _, call := range w.calls {
		result.Calls = append(result.Calls, call)
	}
	if w.result.Telemetry != nil {
		telemetry := *w.result.Telemetry
		result.Telemetry = &telemetry
	}
	return result
}

func (w *QuickTestWriter) usage(v any) {
	u := testObj(v)
	for _, key := range []string{"output_tokens", "completion_tokens", "candidatesTokenCount"} {
		if n, ok := u[key].(float64); ok && n >= 0 {
			count := int64(n)
			w.result.Telemetry.OutputTokens = &count
			break
		}
	}
	details := testObj(u["output_tokens_details"])
	if details == nil {
		details = testObj(u["completion_tokens_details"])
	}
	for _, v := range []any{details["reasoning_tokens"], details["thinking_tokens"], u["thoughtsTokenCount"]} {
		if n, ok := v.(float64); ok && n >= 0 {
			count := int64(n)
			w.result.Telemetry.ReasoningTokens = &count
			break
		}
	}
}
func (w *QuickTestWriter) call(key string, name, args any, appendArgs bool) {
	call := w.calls[key]
	if name := testText(name); name != "" {
		call.Name = name
	}
	if text, ok := args.(string); ok {
		if appendArgs {
			call.Arguments += text
		} else if text != "" {
			call.Arguments = text
		}
	} else if args != nil {
		data, err := json.Marshal(args)
		if err != nil {
			w.err = err
			return
		}
		if string(data) != "{}" {
			call.Arguments = string(data)
		}
	}
	w.calls[key] = call
}
func (w *QuickTestWriter) stop(reason any, allowed ...string) error {
	if reason == nil || reason == "" {
		return nil
	}
	if !slices.Contains(allowed, testText(reason)) {
		return fmt.Errorf("模型未正常结束（%v）", reason)
	}
	w.complete = true
	return nil
}

func (w *QuickTestWriter) consume(data string) error {
	if data == "[DONE]" {
		return nil
	}
	var e testObject
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return fmt.Errorf("测试流事件无效: %w", err)
	}
	if e["error"] != nil || e["type"] == "error" {
		return fmt.Errorf("模型返回错误: %s", data)
	}
	before := len(w.result.Text)
	w.usage(e["usage"])
	var err error
	switch w.protocol {
	case "messages":
		err = w.messages(e)
	case "chat":
		err = w.chat(e)
	case "responses":
		err = w.responses(e)
	case "gemini":
		err = w.gemini(e)
	}
	if len(w.result.Text) > before && w.firstText.IsZero() {
		w.firstText = time.Now()
	}
	return err
}

func (w *QuickTestWriter) messages(e testObject) error {
	delta, block := testObj(e["delta"]), testObj(e["content_block"])
	key := fmt.Sprint(e["index"])
	switch e["type"] {
	case "message_start":
		w.usage(testObj(e["message"])["usage"])
	case "content_block_start":
		switch block["type"] {
		case "text":
			w.result.Text += testText(block["text"])
		case "thinking":
			w.result.Thinking += testText(block["thinking"])
		case "tool_use":
			w.call(key, block["name"], block["input"], false)
		case "refusal":
			return fmt.Errorf("模型拒绝作答")
		}
	case "content_block_delta":
		switch delta["type"] {
		case "text_delta":
			w.result.Text += testText(delta["text"])
		case "thinking_delta":
			w.result.Thinking += testText(delta["thinking"])
		case "input_json_delta":
			w.call(key, nil, delta["partial_json"], true)
		}
	case "message_delta":
		return w.stop(delta["stop_reason"], "end_turn", "stop_sequence", "tool_use")
	case "message_stop":
		w.messageStop = true
	}
	return w.err
}
func (w *QuickTestWriter) chat(e testObject) error {
	choice := testFirst(e["choices"])
	delta := testObj(choice["delta"])
	if delta == nil {
		delta = testObj(choice["message"])
	}
	if delta["refusal"] != nil {
		return fmt.Errorf("模型拒绝作答")
	}
	w.result.Text += testText(delta["content"])
	w.result.Thinking += testText(delta["reasoning_content"]) + testText(delta["reasoning"])
	for _, value := range testList(delta["tool_calls"]) {
		call := testObj(value)
		fn := testObj(call["function"])
		w.call(fmt.Sprint(call["index"]), fn["name"], fn["arguments"], true)
	}
	return w.stop(choice["finish_reason"], "stop", "tool_calls")
}
func (w *QuickTestWriter) responses(e testObject) error {
	kind := testText(e["type"])
	if slices.Contains([]string{"response.failed", "response.incomplete", "response.refusal.delta", "response.refusal.done"}, kind) {
		return fmt.Errorf("响应失败、截断或被拒绝")
	}
	switch kind {
	case "response.output_text.delta":
		w.result.Text += testText(e["delta"])
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		w.result.Thinking += testText(e["delta"])
	case "response.function_call_arguments.delta":
		w.call(fmt.Sprint(e["output_index"]), nil, e["delta"], true)
	case "response.output_item.added", "response.output_item.done":
		item := testObj(e["item"])
		if item["type"] == "function_call" {
			w.call(fmt.Sprint(e["output_index"]), item["name"], item["arguments"], false)
		}
	case "response.completed":
		response := testObj(e["response"])
		if response["error"] != nil || response["status"] != nil && response["status"] != "completed" {
			return fmt.Errorf("模型未正常结束")
		}
		w.usage(response["usage"])
		text := testText(response["output_text"])
		for index, value := range testList(response["output"]) {
			item := testObj(value)
			if item["type"] == "reasoning" && w.result.Thinking == "" {
				for _, value := range testList(item["summary"]) {
					w.result.Thinking += testText(testObj(value)["text"])
				}
			}
			if item["type"] == "function_call" {
				w.call(strconv.Itoa(index), item["name"], item["arguments"], false)
			}
			for _, value := range testList(item["content"]) {
				part := testObj(value)
				if part["type"] == "refusal" {
					return fmt.Errorf("模型拒绝作答")
				}
				if part["type"] == "output_text" && response["output_text"] == nil {
					text += testText(part["text"])
				}
			}
		}
		if w.result.Text == "" {
			w.result.Text = text
		}
		w.complete = true
	}
	return w.err
}
func (w *QuickTestWriter) gemini(e testObject) error {
	if testObj(e["promptFeedback"])["blockReason"] != nil {
		return fmt.Errorf("模型拒绝作答")
	}
	w.usage(e["usageMetadata"])
	candidate := testFirst(e["candidates"])
	for _, value := range testList(testObj(candidate["content"])["parts"]) {
		part := testObj(value)
		if part["thought"] == true {
			w.result.Thinking += testText(part["text"])
		} else {
			w.result.Text += testText(part["text"])
		}
		if fn := testObj(part["functionCall"]); fn != nil {
			w.call(strconv.Itoa(len(w.calls)), fn["name"], fn["args"], false)
		}
	}
	return w.stop(candidate["finishReason"], "STOP")
}
