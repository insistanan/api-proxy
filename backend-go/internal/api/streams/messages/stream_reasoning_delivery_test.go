package messages

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/providers"
)

// 上游持续思考时就应下发 thinking_delta，不能等 thinking 块或整轮结束。
func TestReasoningDelivery_FlushesBeforeUpstreamCompletes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider providers.Provider
		prefix   string
		tail     string
	}{
		{
			name:     "Messages",
			provider: &providers.ClaudeProvider{},
			prefix: "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"model\":\"m\",\"usage\":{\"input_tokens\":10}}}\n\n" +
				"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"visible-now\"}}\n\n",
			tail: "data: {\"type\":\"content_block_stop\",\"index\":0}\n\ndata: {\"type\":\"message_stop\"}\n\n",
		},
		{
			name:     "Chat to Messages",
			provider: &providers.OpenAIProvider{},
			prefix:   "data: {\"id\":\"c\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"visible-now\"}}]}\n\n",
			tail:     "data: {\"id\":\"c\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader, writer := io.Pipe()
				defer writer.Close()
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				response := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}
				finished := make(chan error, 1)
				go func() {
					_, err := HandleStreamResponse(c, response, tc.provider, &config.EnvConfig{}, time.Now(), &config.UpstreamConfig{}, nil, "m")
					finished <- err
				}()
				_, err := io.WriteString(writer, tc.prefix)
				require.NoError(t, err)
				synctest.Wait()
				require.Contains(t, recorder.Body.String(), `"thinking":"visible-now"`)
				require.True(t, recorder.Flushed)
				require.NotContains(t, recorder.Body.String(), "message_stop")
				time.Sleep(3 * time.Minute) // 虚拟时间：上游尚未结束，客户端已经收到思考。
				select {
				case err := <-finished:
					t.Fatalf("上游未结束却提前退出: %v", err)
				default:
				}
				_, err = io.WriteString(writer, tc.tail)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				require.NoError(t, <-finished)
			})
		})
	}
}
