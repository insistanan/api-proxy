package messages

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/providers"
)

// 文本逐字输出中途上游卡住时按正文空闲超时中止；思考阶段的沉默仍按基础超时等待。
func TestHandleStreamResponseContentIdleTimeoutOnlyDuringText(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, blockType, delta string
		stall                  bool
	}{
		{"文本输出中卡住", "text", `{"type":"text_delta","text":"hel"}`, true},
		{"思考期间沉默不收紧", "thinking", `{"type":"thinking_delta","thinking":"想"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"model\":\"claude\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n"+
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":%q}}\n\n"+
					"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":%s}\n\n", tc.blockType, tc.delta)
				w.(http.Flusher).Flush()
				if tc.stall {
					<-r.Context().Done()
					return
				}
				select {
				case <-time.After(600 * time.Millisecond):
				case <-r.Context().Done():
					return
				}
				_, _ = fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
					"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n"+
					"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			defer server.Close()

			upstreamReq, err := http.NewRequest(http.MethodPost, server.URL, nil)
			require.NoError(t, err)
			resp, err := httpclient.Send(upstreamReq, httpclient.SendOptions{
				IsStream: true, ResponseHeaderTimeout: 5 * time.Second,
				StreamIdleTimeout: time.Minute, StreamContentIdleTimeout: 200 * time.Millisecond, StreamLabel: "Messages",
			})
			require.NoError(t, err)
			defer resp.Body.Close()

			requestBody := []byte(`{"model":"claude","messages":[{"role":"user","content":"hi"}]}`)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(requestBody))
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "test-upstream"}}
			started := time.Now()
			_, err = HandleStreamResponse(c, resp, &providers.ClaudeProvider{}, &config.EnvConfig{}, started, upstream, requestBody, "claude")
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
func TestHandleStreamResponseConvertedUpstreamKeepsBaseIdleTimeoutAfterText(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		provider providers.Provider
		text     string
		tool     string
	}{
		{
			"Chat上游", &providers.OpenAIProvider{},
			`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hel"}}]}`,
			`{"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"run","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}` + "\n\ndata: [DONE]",
		},
		{
			"Gemini上游", &providers.GeminiProvider{},
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"hel"}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"run","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.text)
				w.(http.Flusher).Flush()
				select {
				case <-time.After(600 * time.Millisecond):
				case <-r.Context().Done():
					return
				}
				_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.tool)
			}))
			defer server.Close()

			upstreamReq, err := http.NewRequest(http.MethodPost, server.URL, nil)
			require.NoError(t, err)
			resp, err := httpclient.Send(upstreamReq, httpclient.SendOptions{
				IsStream: true, ResponseHeaderTimeout: 5 * time.Second,
				StreamIdleTimeout: time.Minute, StreamContentIdleTimeout: 200 * time.Millisecond, StreamLabel: "Messages",
			})
			require.NoError(t, err)
			defer resp.Body.Close()

			requestBody := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(requestBody))
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "test-upstream"}}
			_, err = HandleStreamResponse(c, resp, tc.provider, &config.EnvConfig{}, time.Now(), upstream, requestBody, "m")
			require.NoError(t, err)
			require.Contains(t, recorder.Body.String(), `"type":"tool_use"`)
		})
	}
}
