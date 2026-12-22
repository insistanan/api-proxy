package gemini

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/codec"
)

type geminiResetBody struct {
	*strings.Reader
	err error
}

func (b *geminiResetBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		return n, b.err
	}
	return n, err
}
func (b *geminiResetBody) Close() error { return nil }

func TestGeminiEntry_LargeEventsAndMidstreamFailure(t *testing.T) {
	large := strings.Repeat("x", 2*1024*1024)
	for _, protocol := range []struct{ name, payload, terminal string }{
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":%q}]}}]}`, `{"candidates":[{"finishReason":"STOP"}]}`},
		{"claude", `{"type":"content_block_delta","delta":{"type":"text_delta","text":%q}}`, `{"type":"message_stop"}`},
		{"openai", `{"choices":[{"delta":{"content":%q}}]}`, `{"choices":[{"finish_reason":"stop"}]}`},
	} {
		for _, failure := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/失败=%v", protocol.name, failure), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
				tail := "data: " + protocol.terminal + "\n\n"
				if failure {
					tail = "data: {\"error\":{\"message\":\"upstream boom\"}}\n\n" + tail
				}
				body := io.NopCloser(strings.NewReader("data: " + fmt.Sprintf(protocol.payload, large) + "\n\n" + tail))
				_, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: body}, protocol.name, &config.EnvConfig{}, time.Now())
				require.Contains(t, recorder.Body.String(), large)
				if failure {
					require.ErrorContains(t, err, "upstream boom")
					require.Equal(t, 1, strings.Count(recorder.Body.String(), `"error":`))
					require.Contains(t, recorder.Body.String(), "upstream boom")
					require.NotContains(t, recorder.Body.String(), `"finishReason"`)
				} else {
					require.NoError(t, err)
					require.Equal(t, 1, strings.Count(recorder.Body.String(), `"finishReason":"STOP"`))
				}
			})
		}
	}
}

func TestGeminiEntry_SeparatesTruncatedAndRejectedEvents(t *testing.T) {
	for _, tc := range []struct {
		protocol, data string
		want           error
		reason         string
	}{
		{"gemini", `{"candidates":`, codec.ErrTruncatedEvent, "sse_truncated"},
		{"openai", `{"choices":`, codec.ErrTruncatedEvent, "sse_truncated"},
		{"openai", "{\"choices\":\n\n", codec.ErrInvalidEvent, "sse_invalid"},
		{"openai", `{"choices":[false]}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"openai", `{"choices":[{"index":"0"}]}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"openai", `{"choices":[{"index":1}]}`, codec.ErrResponseConversion, "response_conversion"},
		{"openai", `{"choices":[{},{}]}`, codec.ErrResponseConversion, "response_conversion"},
		{"openai", `{"choices":[{"delta":{"audio":{"id":"a"}}}]}`, codec.ErrResponseConversion, "response_conversion"},
		{"claude", `{"type":"message_start","message":{"usage":false}}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"claude", `{"type":"message_delta","delta":{"stop_reason":false}}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"claude", `{"type":"message_delta","delta":{"stop_reason":"pause_turn"}}`, codec.ErrResponseConversion, "response_conversion"},
		{"openai", `{"choices":[{"finish_reason":42}]}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"openai", `{"choices":[{"finish_reason":"custom_stop"}]}`, codec.ErrResponseConversion, "response_conversion"},
		{"responses", `{"type":"response.incomplete","response":{"incomplete_details":{"reason":false}}}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"responses", `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"extension"}}}`, codec.ErrResponseConversion, "response_conversion"},
		{"responses", `{"type":"response.output_item.done","item":{"type":"function_call","name":"f","arguments":"[]"}}`, codec.ErrInvalidEvent, "sse_invalid"},
		{"responses", `[DONE]`, codec.ErrStreamIncomplete, "stream_incomplete"},
	} {
		t.Run(tc.protocol+"/"+tc.want.Error(), func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: " + tc.data))}
			_, err := handleStreamSuccess(c, resp, tc.protocol, &config.EnvConfig{}, time.Now())
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			require.False(t, c.Writer.Written())
		})
	}
}

func TestGeminiEntry_SeparatesInvalidJSONFieldsFromUnsupportedReason(t *testing.T) {
	for _, tc := range []struct{ protocol, body, reason string }{
		{"claude", `{"content":[{"type":"tool_use","name":"f","input":false}],"stop_reason":"tool_use"}`, "invalid_response"},
		{"openai", `{"choices":[{"message":{},"finish_reason":"stop"}],"usage":false}`, "invalid_response"},
		{"responses", `{"output":[]}`, "invalid_response"},
		{"responses", `{"status":"incomplete","output":[]}`, "invalid_response"},
		{"responses", `{"status":"incomplete","incomplete_details":{"reason":false},"output":[]}`, "invalid_response"},
		{"responses", `{"status":"incomplete","incomplete_details":{"reason":"extension"},"output":[]}`, "response_conversion"},
		{"responses", `{"status":"completed","output":[{"type":"function_call","name":"f","arguments":"null"}]}`, "invalid_response"},
	} {
		t.Run(tc.protocol+"/"+tc.reason, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:generateContent", nil)
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}
			_, err := handleSuccess(c, resp, tc.protocol, &config.EnvConfig{MaxRequestBodySize: 1 << 20}, time.Now(), false)
			require.Error(t, err)
			require.Equal(t, tc.reason, httpclient.BodyErrorType(err, "response_processing"))
			require.False(t, c.Writer.Written())
		})
	}
}

func TestGeminiEntryStreamLifecycle(t *testing.T) {
	resetErr := errors.New("read tcp: wsarecv: An existing connection was forcibly closed by the remote host.")
	for _, protocol := range []struct{ name, prefix, terminal string }{
		{"gemini", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}\n\n", `data: {"candidates":[{"finishReason":"STOP"}]}`},
		{"claude", "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n", `data: {"type":"message_stop"}`},
		{"openai", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n", `data: {"choices":[{"finish_reason":"stop"}]}`},
	} {
		for _, readErr := range []error{io.EOF, resetErr} {
			for _, complete := range []bool{false, true} {
				t.Run(protocol.name+"/"+readErr.Error()+"/"+map[bool]string{false: "截断", true: "完成"}[complete], func(t *testing.T) {
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
					sse := protocol.prefix
					if complete {
						sse += protocol.terminal
					}
					_, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: &geminiResetBody{Reader: strings.NewReader(sse), err: readErr}}, protocol.name, &config.EnvConfig{}, time.Now())
					if complete {
						require.NoError(t, err)
						require.Equal(t, 1, strings.Count(recorder.Body.String(), `"finishReason":"STOP"`))
						require.True(t, strings.HasSuffix(recorder.Body.String(), "\n\n"))
					} else {
						if readErr == io.EOF {
							require.ErrorIs(t, err, io.ErrUnexpectedEOF)
						} else {
							require.ErrorIs(t, err, readErr)
						}
						require.NotContains(t, recorder.Body.String(), `"finishReason"`)
					}
				})
			}
		}
	}
}

func TestGeminiEntryLateUsageAndInvalidPayload(t *testing.T) {
	for _, tc := range []struct{ upstream, sse string }{
		{"gemini", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"late\"}]}}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":8}}"},
		{"openai", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"late\"}}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":8}}\n\ndata: [DONE]"},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
		usage, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.sse))}, tc.upstream, &config.EnvConfig{}, time.Now())
		require.NoError(t, err)
		require.Equal(t, 8, usage.OutputTokens)
		require.Contains(t, recorder.Body.String(), `"candidatesTokenCount":8`)
		require.NotContains(t, recorder.Body.String(), "late")
		require.Equal(t, 1, strings.Count(recorder.Body.String(), `"finishReason":"STOP"`))
	}
	for _, upstream := range []string{"gemini", "claude", "openai"} {
		for _, payload := range []string{`{broken`, `null`, `{"error":{"message":"boom"}}`} {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
			_, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: " + payload))}, upstream, &config.EnvConfig{}, time.Now())
			require.Error(t, err)
			require.NotContains(t, recorder.Body.String(), `"finishReason"`)
		}
	}
}

type geminiBlockingBody struct {
	started   chan struct{}
	closed    chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
}

func (b *geminiBlockingBody) Read([]byte) (int, error) {
	b.startOnce.Do(func() { close(b.started) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *geminiBlockingBody) Close() error { b.closeOnce.Do(func() { close(b.closed) }); return nil }

func TestGeminiEntryCancellationUnblocksRead(t *testing.T) {
	for _, encoding := range []string{"", "gzip"} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil).WithContext(ctx)
		body := &geminiBlockingBody{started: make(chan struct{}), closed: make(chan struct{})}
		header := make(http.Header)
		if encoding != "" {
			header.Set("Content-Encoding", encoding)
		}
		done := make(chan error, 1)
		go func() {
			_, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: header, Body: body}, "gemini", &config.EnvConfig{}, time.Now())
			done <- err
		}()
		select {
		case <-body.started:
		case <-time.After(time.Second):
			t.Fatal("读取未开始")
		}
		cancel()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(time.Second):
			t.Fatal("取消未解除读取阻塞")
		}
	}
}

type geminiFailWriter struct {
	gin.ResponseWriter
	err error
}

func (w *geminiFailWriter) Write([]byte) (int, error) { return 0, w.err }

func TestGeminiEntryPropagatesWriteFailure(t *testing.T) {
	writeErr := errors.New("downstream write failed")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/m:streamGenerateContent", nil)
	c.Writer = &geminiFailWriter{ResponseWriter: c.Writer, err: writeErr}
	body := `data: {"candidates":[{"content":{"parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	usage, err := handleStreamSuccess(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, "gemini", &config.EnvConfig{}, time.Now())
	require.ErrorIs(t, err, writeErr)
	require.NotNil(t, usage)
	require.Equal(t, 10, usage.InputTokens)
	require.Equal(t, 5, usage.OutputTokens)
}
