package responses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

type responsesResetBody struct {
	*strings.Reader
	err error
}

func TestResponsesSessionCollector_EventLimit(t *testing.T) {
	for _, wire := range []string{"data: [DONE]\n\n", "event: ping\ndata: \ndata: \n\n"} {
		collector := newResponsesStreamSessionCollector(int64(len(wire) - 1))
		collector.consumeEvent(wire)
		collector.reader.Release()
		require.ErrorIs(t, collector.Err(), codec.ErrResponseLimit)
	}
}

func TestResponsesSessionCollectorReusesReaderAcrossEvents(t *testing.T) {
	collector := newResponsesStreamSessionCollector(codec.DefaultMaxSSEEventBytes)
	defer collector.reader.Release()
	collector.consumeEvent("event: response.output_text.delta\ndata: {\ndata: \"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"甲\"}\n\n")
	require.NoError(t, collector.Err())
	collector.consumeEvent("data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"乙\"}")
	require.NoError(t, collector.Err())
	collector.consumeEvent("data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"status\":\"completed\"}}\n\n")
	require.NoError(t, collector.Err())
	items := collector.Items()
	require.NoError(t, collector.Err())
	require.Len(t, items, 1)
	require.Equal(t, "甲乙", items[0].Content.([]interface{})[0].(map[string]interface{})["text"])
}

func BenchmarkResponsesSessionCollectorDeltas(b *testing.B) {
	const event = "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"上下文 example\"}\n\n"
	b.ReportAllocs()
	for b.Loop() {
		collector := newResponsesStreamSessionCollector(codec.DefaultMaxSSEEventBytes)
		for range 2000 {
			collector.consumeEvent(event)
		}
		collector.reader.Release()
		if err := collector.Err(); err != nil {
			b.Fatal(err)
		}
	}
}

func (b *responsesResetBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		return n, b.err
	}
	return n, err
}
func (b *responsesResetBody) Close() error { return nil }

// newResponsesTestContext 在 chi 接入层之外构造单一请求的交付上下文。
func newResponsesTestContext(w http.ResponseWriter) *common.Context {
	return &common.Context{Writer: middleware.Track(w), Request: httptest.NewRequest(http.MethodPost, "/v1/responses", nil)}
}

// withResponsesLifecycleWriter 在已有交付上下文上替换写出器，保留状态跟踪。
func withResponsesLifecycleWriter(c *common.Context, w *responsesLifecycleWriter) {
	w.ResponseWriter = c.Writer
	c.Writer = middleware.Track(w)
}

func runResponsesLifecycleStream(t *testing.T, c *common.Context, upstream string, body io.ReadCloser) (*types.Usage, error) {
	t.Helper()
	return runResponsesLifecycleResponse(t, c, upstream, &http.Response{StatusCode: 200, Header: make(http.Header), Body: body})
}

func runResponsesLifecycleResponse(t *testing.T, c *common.Context, upstream string, resp *http.Response) (*types.Usage, error) {
	t.Helper()
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 100, 10000)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	requestJSON := []byte(`{"model":"m","input":"hello"}`)
	require.NoError(t, beginResponsesTurn(c, manager, requestJSON, ""))
	defer closeResponsesTurn(c)
	return handleStreamSuccess(responsesStreamInput{
		HTTP:                c,
		Resp:                resp,
		UpstreamType:        upstream,
		EnvConfig:           &config.EnvConfig{},
		SessionManager:      manager,
		StartTime:           time.Now(),
		OriginalReq:         &types.ResponsesRequest{Model: "m", Input: "hello"},
		OriginalRequestJSON: requestJSON,
		UsageRequestJSON:    requestJSON,
	})
}

func TestValidateResponsesInput_OnlyUserPromptsCountTowardLimit(t *testing.T) {
	input := json.RawMessage(`[
		{"type":"function_call_output","call_id":"c1","output":"tool result"},
		{"type":"message","role":"assistant","content":"assistant history"},
		{"role":"user","content":"one"},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"one"},{"type":"input_text","text":"two"}]},
		{"type":"message","content":"three"},
		{"type":"message","content":"four"}
	]`)
	prompts, err := validateResponsesInput(input)
	require.NoError(t, err)
	require.Equal(t, []string{"one", "two", "three"}, prompts)
	_, err = validateResponsesInput(json.RawMessage(`[{"type":"message","content":["one","two","three"]},{}]`))
	require.ErrorContains(t, err, "第 1 项缺少 type")
}

func TestResponsesHistory_VisionFlagUsesParsedInput(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		vision      bool
	}{
		{"纯文本", `"hello"`, false},
		{"消息图片", `[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}]`, true},
		{"工具结果图片", `[{"type":"function_call_output","call_id":"call1","output":[{"type":"input_image","image_url":"https://example.test/a.png"}]}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 0, 0)
			require.NoError(t, err)
			t.Cleanup(manager.Stop)
			body := []byte(`{"model":"m","input":` + tc.input + `}`)
			var request types.ResponsesRequest
			require.NoError(t, json.Unmarshal(body, &request))
			c := newResponsesTestContext(httptest.NewRecorder())
			require.NoError(t, beginResponsesTurn(c, manager, body, ""))
			defer closeResponsesTurn(c)
			require.NoError(t, commitResponsesTurn(c, manager, &request, []types.ResponsesItem{{Type: "message", Role: "assistant", Content: "answer"}}, 0, "r1", "owner", false, false))
			history, err := manager.GetOrCreateSessionForConversation(context.Background(), "r1", "")
			require.NoError(t, err)
			require.Equal(t, tc.vision, history.HasVisionContent)
		})
	}
}

func TestResponsesStreamLifecycle(t *testing.T) {
	resetErr := errors.New("read tcp: wsarecv: An existing connection was forcibly closed by the remote host.")
	prefix := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n"
	for _, tc := range []struct {
		name, tail string
		complete   bool
	}{
		{"截断", "", false},
		{"完成后额外内容", "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":8}}}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"late\"}\n\n", true},
		{"incomplete没有末尾换行", `data: {"type":"response.incomplete","response":{"id":"r1","status":"incomplete","output":[],"usage":{"input_tokens":10,"output_tokens":8}}}`, true},
		{"失败事件", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"boom\"}}}\n\n", false},
		{"完成类型中的失败状态", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"boom\"}}}\n\n", false},
		{"非法JSON", "data: {broken\n\n", false},
	} {
		for _, readErr := range []error{io.EOF, resetErr} {
			t.Run(tc.name+"/"+readErr.Error(), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c := newResponsesTestContext(recorder)
				usage, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, &responsesResetBody{Reader: strings.NewReader(prefix + tc.tail), err: readErr})
				if tc.complete {
					require.NoError(t, err)
					require.Equal(t, 8, usage.OutputTokens)
					require.True(t, strings.HasSuffix(recorder.Body.String(), "\n\n"))
					reader := codec.NewSSEEventReader(c.Request.Context(), strings.NewReader(recorder.Body.String()))
					require.True(t, reader.Scan())
					require.JSONEq(t, `{"type":"response.output_text.delta","delta":"hello"}`, reader.Event().Data)
					require.True(t, reader.Scan())
					require.Regexp(t, `"type"\s*:\s*"response\.(completed|incomplete)"`, reader.Event().Data)
					require.False(t, reader.Scan())
					require.NoError(t, reader.Err())
				} else {
					require.Error(t, err)
					switch {
					case tc.tail == "" && readErr == io.EOF:
						require.ErrorIs(t, err, codec.ErrStreamIncomplete)
						require.ErrorIs(t, err, io.ErrUnexpectedEOF)
					case tc.tail == "":
						require.ErrorIs(t, err, readErr)
						require.NotErrorIs(t, err, codec.ErrStreamIncomplete)
					case strings.Contains(tc.tail, "boom"):
						require.ErrorAs(t, err, new(*codec.StreamEventError))
					default:
						require.ErrorIs(t, err, codec.ErrInvalidEvent)
					}
					require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: error\n"))
					require.NotContains(t, recorder.Body.String(), `"type":"response.completed"`)
					if strings.Contains(tc.tail, "boom") {
						require.Contains(t, recorder.Body.String(), "boom")
					}
				}
				require.NotContains(t, recorder.Body.String(), "late")
			})
		}
	}
}

func TestResponsesStream_BufferingSeparatesMissingTerminalFromEmptyOutput(t *testing.T) {
	for _, tc := range []struct {
		name, payload, reason string
		retry                 bool
	}{
		{"空流", "", "empty_response", true},
		{"仅创建事件", `{"type":"response.created","response":{"id":"r1"}}`, "stream_incomplete", true},
		{"未完成终态无输出", `{"type":"response.incomplete","response":{"id":"r1","status":"incomplete","output":[]}}`, "empty_response", true},
		{"终态无输出", `{"type":"response.completed","response":{"id":"r1","output":[]}}`, "empty_response", true},
		{"明确满载", `{"type":"response.failed","response":{"error":{"message":"model is at capacity"}}}`, "model_capacity", true},
		{"额度不足", `{"type":"response.failed","response":{"error":{"code":"insufficient_quota","message":"model is at capacity"}}}`, "quota", false},
		{"事件格式损坏", `{broken`, "sse_invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newResponsesTestContext(httptest.NewRecorder())
			wire := ""
			if tc.payload != "" {
				wire = "data: " + tc.payload + "\n\n"
			}
			_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(wire)))
			require.Error(t, err)
			require.False(t, c.Writer.Written())
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			require.Equal(t, tc.reason == "empty_response", errors.Is(err, codec.ErrEmptyResponse))
			require.Equal(t, tc.reason == "stream_incomplete", errors.Is(err, codec.ErrStreamIncomplete))
			require.Equal(t, tc.reason == "stream_incomplete", errors.Is(err, io.ErrUnexpectedEOF))
			var retry *proxycore.RetrySameCandidateError
			require.Equal(t, tc.retry, errors.As(err, &retry))
		})
	}
}

func TestResponsesConversion_SeparatesUnsupportedShapeFromInvalidData(t *testing.T) {
	for _, tc := range []struct {
		protocol, payload, reason string
		stream                    bool
	}{
		{"claude", `{"content":[],"stop_reason":null}`, "invalid_response", false},
		{"claude", `{"content":[{"type":"tool_use","id":"a","name":"f","input":null}],"stop_reason":"tool_use"}`, "invalid_response", false},
		{"claude", `{"type":"message_delta","delta":{"stop_reason":42}}`, "sse_invalid", true},
		{"openai", `{"choices":[{"delta":{},"finish_reason":false}]}`, "sse_invalid", true},
		{"claude", `{"content":[],"stop_reason":"pause_turn"}`, "response_conversion", false},
		{"claude", `{"type":"message_delta","delta":{"stop_reason":"pause_turn"}}`, "response_conversion", true},
		{"openai", `{"choices":[]}`, "invalid_response", false},
		{"openai", `{"choices":[{"message":{},"finish_reason":false}]}`, "invalid_response", false},
		{"openai", `{"choices":[{"message":{},"finish_reason":"custom_stop"}]}`, "response_conversion", false},
		{"openai", `{"choices":[{"delta":{},"finish_reason":"custom_stop"}]}`, "response_conversion", true},
		{"openai", `{"choices":[{},{}]}`, "response_conversion", false},
		{"openai", `{"choices":[{},{}]}`, "response_conversion", true},
		{"openai", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"f","arguments":"[]"}}]},"finish_reason":"tool_calls"}]}`, "sse_invalid", true},
		{"gemini", `{"candidates":[false]}`, "invalid_response", false},
		{"gemini", `{"candidates":[false]}`, "sse_invalid", true},
		{"gemini", `{"candidates":[{},{}]}`, "response_conversion", false},
		{"gemini", `{"candidates":[{},{}]}`, "response_conversion", true},
		{"gemini", `{"candidates":[{"content":{"parts":[false]}}]}`, "sse_invalid", true},
		{"gemini", `{"candidates":[{"content":{"parts":[{"inlineData":{}}]}}]}`, "response_conversion", true},
	} {
		t.Run(fmt.Sprintf("%s/stream=%t/%s", tc.protocol, tc.stream, tc.reason), func(t *testing.T) {
			var err error
			if tc.stream {
				c := newResponsesTestContext(httptest.NewRecorder())
				body := io.NopCloser(strings.NewReader("data: " + tc.payload + "\n\n"))
				_, err = runResponsesLifecycleStream(t, c, tc.protocol, body)
				require.False(t, c.Writer.Written())
			} else {
				_, err = converters.ConvertUpstreamResponseToResponses(tc.protocol, []byte(`{}`), []byte(tc.payload), "")
			}
			require.Error(t, err)
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			if !tc.stream {
				// 不能把普通响应的候选数量限制当成入站请求不支持，改变故障转移结果。
				require.False(t, types.IsUnsupportedProtocol(err))
			}
		})
	}
}

func TestResponsesStream_OverLimitAfterFinishReason(t *testing.T) {
	recorder := httptest.NewRecorder()
	c := newResponsesTestContext(recorder)
	const frame = `data: {"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}]}` + "\n\n"
	body := &responsesResetBody{Reader: strings.NewReader(frame), err: codec.ErrResponseLimit}
	_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamOpenAI, body)
	require.ErrorIs(t, err, codec.ErrResponseLimit)
	require.Contains(t, recorder.Body.String(), "hello")
	require.Contains(t, recorder.Body.String(), "event: error")
	require.NotContains(t, recorder.Body.String(), "response.completed")
}

func TestResponsesStreamTruncatedEventKeepsReadError(t *testing.T) {
	recorder := httptest.NewRecorder()
	c := newResponsesTestContext(recorder)
	body := &responsesResetBody{Reader: strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hel"), err: httpclient.ErrStreamIdleTimeout}
	_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, body)
	require.ErrorIs(t, err, httpclient.ErrStreamIdleTimeout)
	require.Equal(t, "stream_idle_timeout", httpclient.BodyErrorType(err, "response_processing"))
	require.ErrorContains(t, err, "JSON 数据被截断")
	require.NotContains(t, err.Error(), "无效 JSON")
}

// 文本逐字输出中途上游卡住时按正文空闲超时中止；推理摘要之后的沉默仍按基础超时等待。
func TestResponsesStreamContentIdleTimeoutOnlyDuringText(t *testing.T) {
	for _, tc := range []struct {
		name, first string
		stall       bool
	}{
		{"文本输出中卡住", `{"type":"response.output_text.delta","delta":"hel"}`, true},
		{"推理摘要后沉默不收紧", `{"type":"response.reasoning_summary_text.delta","delta":"想"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tail := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
			resp := idleTimeoutResponse(t, "data: "+tc.first+"\n\n", tail, tc.stall)

			c := newResponsesTestContext(httptest.NewRecorder())
			started := time.Now()
			_, err := runResponsesLifecycleResponse(t, c, converters.ResponsesUpstreamResponses, resp)
			if tc.stall {
				require.ErrorIs(t, err, httpclient.ErrStreamIdleTimeout)
				require.Less(t, time.Since(started), 5*time.Second)
				return
			}
			require.NoError(t, err)
		})
	}
}

// 转换路径的文本块要等到工具调用才关闭，生成工具参数期间的沉默不能按正文超时中止。
func TestResponsesConvertedStreamKeepsBaseIdleTimeoutAfterText(t *testing.T) {
	for _, tc := range []struct{ upstream, text, tool string }{
		{
			converters.ResponsesUpstreamOpenAI,
			`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hel"}}]}`,
			`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"run","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}` + "\n\ndata: [DONE]",
		},
		{
			converters.ResponsesUpstreamGemini,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"hel"}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"run","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
	} {
		t.Run(tc.upstream, func(t *testing.T) {
			resp := idleTimeoutResponse(t, "data: "+tc.text+"\n\n", "data: "+tc.tool+"\n\n", false)

			recorder := httptest.NewRecorder()
			c := newResponsesTestContext(recorder)
			_, err := runResponsesLifecycleResponse(t, c, tc.upstream, resp)
			require.NoError(t, err)
			require.Contains(t, recorder.Body.String(), `"type":"function_call"`)
		})
	}
}

func TestResponsesConvertedStreamUsageTail(t *testing.T) {
	for _, tc := range []struct{ upstream, sse string }{
		{converters.ResponsesUpstreamGemini, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"late\"}]}}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":8}}"},
		{converters.ResponsesUpstreamOpenAI, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":8}}"},
	} {
		t.Run(tc.upstream, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c := newResponsesTestContext(recorder)
			usage, err := runResponsesLifecycleStream(t, c, tc.upstream, io.NopCloser(strings.NewReader(tc.sse)))
			require.NoError(t, err)
			require.Equal(t, 8, usage.OutputTokens)
			require.Equal(t, 1, strings.Count(recorder.Body.String(), `"type":"response.completed"`))
			require.Contains(t, recorder.Body.String(), `"output_tokens":8`)
			require.NotContains(t, recorder.Body.String(), "late")
		})
	}
}

type responsesLifecycleWriter struct {
	http.ResponseWriter
	cancel       context.CancelFunc
	cancelOnType string
	fail         error
	failOnType   string
}

func (w *responsesLifecycleWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *responsesLifecycleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *responsesLifecycleWriter) Write(data []byte) (int, error) {
	if w.fail != nil && (w.failOnType == "" || strings.Contains(string(data), `"type":"`+w.failOnType+`"`)) {
		return 0, w.fail
	}
	n, err := w.ResponseWriter.Write(data)
	cancelOnType := w.cancelOnType
	if cancelOnType == "" {
		cancelOnType = "response.output_item.done"
	}
	if strings.Contains(string(data), `"type":"`+cancelOnType+`"`) {
		w.cancel()
	}
	return n, err
}

func TestResponsesStream_FailedNotificationRetainsMissingTerminal(t *testing.T) {
	c := newResponsesTestContext(httptest.NewRecorder())
	withResponsesLifecycleWriter(c, &responsesLifecycleWriter{fail: io.ErrClosedPipe, failOnType: "error"})
	wire := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n"
	_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(wire)))
	require.ErrorIs(t, err, codec.ErrStreamIncomplete)
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.True(t, types.IsDownstreamWriteError(err))
	require.Equal(t, http.StatusOK, c.Writer.Status())
}

func TestResponsesStream_TerminalWriteFailurePreservesReportedUsage(t *testing.T) {
	recorder := httptest.NewRecorder()
	c := newResponsesTestContext(recorder)
	writeErr := errors.New("broken pipe")
	withResponsesLifecycleWriter(c, &responsesLifecycleWriter{fail: writeErr, failOnType: "response.completed"})
	sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"output\":[],\"usage\":{\"input_tokens\":100,\"output_tokens\":15,\"input_tokens_details\":{\"cached_tokens\":40}}}}\n\n"
	usage, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
	require.ErrorIs(t, err, writeErr)
	require.NotNil(t, usage)
	require.False(t, usage.Estimated)
	require.Equal(t, 60, usage.InputTokens)
	require.Equal(t, 40, usage.CacheReadInputTokens)
	require.Equal(t, 15, usage.OutputTokens)
}

func TestResponsesToolDeliveryCancellationAndWriteFailure(t *testing.T) {
	for _, completed := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		recorder := httptest.NewRecorder()
		c := newResponsesTestContext(recorder)
		c.Request = c.Request.WithContext(ctx)
		withResponsesLifecycleWriter(c, &responsesLifecycleWriter{cancel: cancel})
		status := "in_progress"
		if completed {
			status = "completed"
		}
		sse := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"tool-response\"}}\n\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc1\",\"type\":\"function_call\",\"status\":\"" + status + "\",\"name\":\"tool\",\"call_id\":\"c1\",\"arguments\":\"{}\"}}\n\n"
		_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
		if completed {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, context.Canceled)
		}
	}
	writeErr := errors.New("downstream write failed")
	recorder := httptest.NewRecorder()
	c := newResponsesTestContext(recorder)
	withResponsesLifecycleWriter(c, &responsesLifecycleWriter{fail: writeErr})
	_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")))
	require.ErrorIs(t, err, writeErr)
}

func TestResponsesCancellationAtDeliveryBoundary(t *testing.T) {
	for _, eventType := range []string{"response.output_text.delta", "response.completed"} {
		t.Run(eventType, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			recorder := httptest.NewRecorder()
			c := newResponsesTestContext(recorder)
			c.Request = c.Request.WithContext(ctx)
			withResponsesLifecycleWriter(c, &responsesLifecycleWriter{cancel: cancel, cancelOnType: eventType})
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":8}}}\n\n"
			usage, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
			if eventType == "response.completed" {
				require.NoError(t, err)
				require.Equal(t, 8, usage.OutputTokens)
			} else {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

func TestResponsesToolCancellationOnlyPersistsDeliveredCompletePrefix(t *testing.T) {
	for _, blockedPrefix := range []bool{false, true} {
		t.Run(fmt.Sprint(blockedPrefix), func(t *testing.T) {
			manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "history.db"), time.Hour, 0, 0)
			require.NoError(t, err)
			defer manager.Stop()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			recorder := httptest.NewRecorder()
			c := newResponsesTestContext(recorder)
			c.Request = c.Request.WithContext(ctx)
			request := []byte(`{"model":"m","input":"hello","stream":true}`)
			require.NoError(t, beginResponsesTurn(c, manager, request, ""))
			defer closeResponsesTurn(c)
			events := []string{`{"type":"response.created","response":{"id":"tool-prefix"}}`}
			if blockedPrefix {
				events = append(events, `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"unfinished","content":[]}}`,
					`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"complete","name":"exec","arguments":"{}"}}`)
				withResponsesLifecycleWriter(c, &responsesLifecycleWriter{cancel: cancel})
			} else {
				events = append(events, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"complete","name":"exec","arguments":"{}"}}`,
					`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"half","name":"exec","arguments":""}}`,
					`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{"}`)
				withResponsesLifecycleWriter(c, &responsesLifecycleWriter{cancel: cancel, cancelOnType: "response.function_call_arguments.delta"})
			}
			body := "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
			_, err = handleStreamSuccess(responsesStreamInput{
				HTTP:                c,
				Resp:                &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))},
				UpstreamType:        "responses",
				EnvConfig:           &config.EnvConfig{},
				SessionManager:      manager,
				StartTime:           time.Now(),
				OriginalReq:         &types.ResponsesRequest{Model: "m", Input: "hello", Stream: true},
				OriginalRequestJSON: request,
				UsageRequestJSON:    request,
			})
			if blockedPrefix {
				require.ErrorContains(t, err, "未完成条目")
				_, known, readErr := manager.ResponseOwner(context.Background(), "tool-prefix")
				require.NoError(t, readErr)
				require.False(t, known)
			} else {
				require.NoError(t, err)
				history, err := manager.GetOrCreateSessionForConversation(context.Background(), "tool-prefix", "")
				require.NoError(t, err)
				require.Len(t, history.Messages, 2)
				require.Equal(t, "complete", history.Messages[1].CallID)
			}
		})
	}
}
func TestResponsesCommitFailurePreservesReportedUsage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "history.db"), time.Hour, 0, 0)
			require.NoError(t, err)
			defer manager.Stop()
			c := newResponsesTestContext(httptest.NewRecorder())
			request := []byte(`{"model":"m","input":"hello"}`)
			require.NoError(t, beginResponsesTurn(c, manager, request, ""))
			defer closeResponsesTurn(c)
			manager.Stop()
			body := `{"id":"save-fails","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":11,"output_tokens":7}}`
			if stream {
				body = "data: {\"type\":\"response.completed\",\"response\":" + body + "}\n\n"
			}
			usage, err := handleSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, &providers.ResponsesProvider{SessionManager: manager}, "responses", &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, manager, time.Now(), &types.ResponsesRequest{Model: "m", Input: "hello", Stream: stream}, request)
			var commitErr *sessionCommitError
			require.ErrorAs(t, err, &commitErr)
			require.NotNil(t, usage)
			require.Equal(t, 11, usage.InputTokens)
			require.Equal(t, 7, usage.OutputTokens)
		})
	}
}

func TestHandleSuccess_ReadFailureUsesDecodeEnvelope(t *testing.T) {
	recorder := httptest.NewRecorder()
	c := newResponsesTestContext(recorder)
	readErr := errors.New("upstream body closed")
	_, err := handleSuccess(c, &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(failingBody{readErr}),
	}, nil, "responses", &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, nil, time.Now(), &types.ResponsesRequest{Model: "m"}, []byte(`{"model":"m"}`))
	require.ErrorIs(t, err, readErr)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	require.Equal(t, "UPSTREAM_RESPONSE_DECODE_FAILED", payload.Error.Code)
	require.Equal(t, "解码上游响应失败", payload.Error.Message)
	require.Equal(t, "server_error", payload.Error.Type)
}

func TestResponsesStream_PlaceholderOnlyFailureKeepsResponseUnwritten(t *testing.T) {
	placeholder := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_0","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg_placeholder","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","sequence_number":2,"output_index":0,"content_index":0,"item_id":"msg_placeholder","delta":" "}`,
		``,
		`event: response.output_text.done`,
		`data: {"type":"response.output_text.done","sequence_number":3,"output_index":0,"content_index":0,"item_id":"msg_placeholder","text":" "}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"id":"msg_placeholder","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" "}]}}`,
		``,
	}, "\n") + "\n"

	t.Run("占位后失败不写出下游以便换渠重试", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c := newResponsesTestContext(recorder)
		sse := placeholder + "event: response.failed\ndata: {\"type\":\"response.failed\",\"sequence_number\":0,\"response\":{\"id\":\"resp_err\",\"status\":\"failed\",\"output\":[],\"error\":{\"code\":\"upstream_error\",\"message\":\"Upstream request failed\"}}}\n\n"
		_, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
		require.ErrorContains(t, err, "upstream stream failed")
		require.False(t, c.Writer.Written(), "仅收到空壳与空白占位时不应提前提交响应")
		require.Empty(t, recorder.Body.String())
	})

	t.Run("占位后到达真实内容原样按序写出", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c := newResponsesTestContext(recorder)
		sse := placeholder +
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":5,\"output_index\":1,\"item\":{\"id\":\"msg_real\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"in_progress\",\"content\":[]}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":6,\"output_index\":1,\"content_index\":0,\"item_id\":\"msg_real\",\"delta\":\"hello\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":7,\"response\":{\"id\":\"resp_0\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"
		usage, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
		require.NoError(t, err)
		require.Equal(t, 5, usage.OutputTokens)
		body := recorder.Body.String()
		require.Contains(t, body, `"id":"msg_placeholder"`)
		require.Contains(t, body, `"delta":"hello"`)
		require.Less(t, strings.Index(body, `"id":"msg_placeholder"`), strings.Index(body, `"delta":"hello"`))
	})

	t.Run("仅输出空白但正常完成时仍交付结果", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c := newResponsesTestContext(recorder)
		sse := placeholder +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":5,\"response\":{\"id\":\"resp_0\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\" \"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n"
		usage, err := runResponsesLifecycleStream(t, c, converters.ResponsesUpstreamResponses, io.NopCloser(strings.NewReader(sse)))
		require.NoError(t, err)
		require.Equal(t, 1, usage.OutputTokens)
		require.Contains(t, recorder.Body.String(), `"type":"response.completed"`)
	})
}

func TestHasResponsesContent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event string
		want  bool
	}{
		{"空壳message不退出缓冲", `data: {"type":"response.output_item.added","item":{"type":"message","content":[]}}` + "\n\n", false},
		{"纯空白message不退出缓冲", `data: {"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"  \n"}]}}` + "\n\n", false},
		{"纯空白delta不退出缓冲", `data: {"type":"response.output_text.delta","delta":" "}` + "\n\n", false},
		{"纯空白text_done不退出缓冲", `data: {"type":"response.output_text.done","text":"\t"}` + "\n\n", false},
		{"空壳reasoning不退出缓冲", `data: {"type":"response.output_item.added","item":{"type":"reasoning","summary":[],"content":[]}}` + "\n\n", false},
		{"带密文reasoning立即退出缓冲", `data: {"type":"response.output_item.added","item":{"type":"reasoning","summary":[],"content":[],"encrypted_content":"gAAAA"}}` + "\n\n", true},
		{"非空白delta立即退出缓冲", `data: {"type":"response.output_text.delta","delta":" 你好"}` + "\n\n", true},
		{"带名称function_call立即退出缓冲", `data: {"type":"response.output_item.added","item":{"type":"function_call","name":"exec","arguments":""}}` + "\n\n", true},
		{"托管工具item立即退出缓冲", `data: {"type":"response.output_item.added","item":{"type":"web_search_call","status":"in_progress"}}` + "\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasResponsesContent(tc.event))
		})
	}
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }

func idleTimeoutResponse(t *testing.T, first, tail string, stall bool) *http.Response {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, first)
		w.(http.Flusher).Flush()
		if stall {
			<-r.Context().Done()
			return
		}
		select {
		case <-time.After(600 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = fmt.Fprint(w, tail)
	}))
	t.Cleanup(server.Close)
	request, err := http.NewRequest(http.MethodPost, server.URL, nil)
	require.NoError(t, err)
	response, err := httpclient.Send(request, httpclient.SendOptions{
		IsStream: true, ResponseHeaderTimeout: 5 * time.Second,
		StreamIdleTimeout: time.Minute, StreamContentIdleTimeout: 200 * time.Millisecond, StreamLabel: "Responses",
	})
	require.NoError(t, err)
	t.Cleanup(func() { response.Body.Close() })
	return response
}
