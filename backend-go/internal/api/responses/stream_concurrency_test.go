package responses

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/converters"
)

// 只保留事故日志中足以重现的事件形状；不含会话、提示词、工具参数或凭据。
const concurrentStreamPrefix = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"diagnostic\",\"status\":\"in_progress\"}}\n\n" +
	"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"diagnostic\"}\n\n"
const concurrentStreamTerminal = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"diagnostic\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"

func TestResponsesStreamLifecycle_ConcurrentHTTPStreams(t *testing.T) {
	for _, mode := range []string{"complete", "truncate", "cancel_one"} {
		t.Run(mode, func(t *testing.T) {
			const concurrency = 32
			var entered atomic.Int32
			ready := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, concurrentStreamPrefix)
				w.(http.Flusher).Flush()
				if entered.Add(1) == concurrency {
					close(ready)
				}
				select {
				case <-ready:
				case <-req.Context().Done():
					return
				}
				if mode == "truncate" {
					return
				}
				if mode == "cancel_one" && req.URL.Path == "/0" {
					<-req.Context().Done()
					return
				}
				_, _ = io.WriteString(w, concurrentStreamTerminal)
			}))
			defer server.Close()
			var wg sync.WaitGroup
			for i := range concurrency {
				wg.Go(func() {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/%d", server.URL, i), strings.NewReader(`{"model":"diagnostic"}`))
					if err != nil {
						t.Error(err)
						return
					}
					resp, err := httpclient.Send(req, httpclient.SendOptions{IsStream: true, ResponseHeaderTimeout: 5 * time.Second, StreamIdleTimeout: 5 * time.Second, StreamContentIdleTimeout: 5 * time.Second})
					if err != nil {
						t.Error(err)
						return
					}
					if mode == "cancel_one" && i == 0 {
						cancel()
						_ = resp.Body.Close()
						return
					}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
					_, err = runResponsesLifecycleResponse(t, c, converters.ResponsesUpstreamResponses, resp)
					if mode == "truncate" {
						assert.False(t, !errors.Is(err, io.ErrUnexpectedEOF), "截断未按 EOF 报错: %v", err)
					} else if err != nil {
						t.Errorf("完整流在并发下失败: %v", err)
					}
				})
			}
			wg.Wait()
			t.Logf("%s: %d 个并发连接验证完成", mode, concurrency)
		})
	}
}
