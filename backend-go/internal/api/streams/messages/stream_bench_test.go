package messages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
)

func benchmarkMessagesStreamEvents() []string {
	events := []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-test\",\"content\":[],\"usage\":{\"input_tokens\":1200,\"output_tokens\":1}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
	}
	delta := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + strings.Repeat("hello 世界 ", 8) + "\"}}\n\n"
	for range 20 {
		events = append(events, delta)
	}
	return append(events,
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":180}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	)
}

func BenchmarkProcessStreamEvent(b *testing.B) {
	gin.SetMode(gin.TestMode)
	envCfg := &config.EnvConfig{}
	events := benchmarkMessagesStreamEvents()
	requestBody := []byte(`{"model":"claude-test","messages":[{"role":"user","content":"hello"}]}`)
	b.ReportAllocs()
	for b.Loop() {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		ctx := NewStreamContext(context.Background(), envCfg)
		for _, event := range events {
			if err := ProcessStreamEvent(c, c.Writer, c.Writer, event, ctx, envCfg, requestBody); err != nil {
				b.Fatal(err)
			}
		}
	}
}
