package messages

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/providers"
)

// 转换型上游在客户端事件里只下发未缓存余量，返回给日志、指标与账本的用量须带上游报告的总量。
func TestHandleStreamResponseKeepsUpstreamInputTotal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		provider providers.Provider
		body     string
	}{
		{
			"Chat上游", &providers.OpenAIProvider{},
			"data: {\"id\":\"c1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n" +
				"data: {\"id\":\"c1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: {\"id\":\"c1\",\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":20,\"prompt_tokens_details\":{\"cached_tokens\":600}}}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			"Gemini上游", &providers.GeminiProvider{},
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}],\"modelVersion\":\"m\"}\n\n" +
				"data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{}}],\"usageMetadata\":{\"promptTokenCount\":1000,\"cachedContentTokenCount\":600,\"candidatesTokenCount\":20}}\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestBody := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(requestBody))
			resp := &http.Response{Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			usage, err := HandleStreamResponse(c, resp, tc.provider, &config.EnvConfig{}, time.Now(), &config.UpstreamConfig{}, requestBody, "m")
			require.NoError(t, err)
			require.NotNil(t, usage)
			require.Equal(t, 400, usage.InputTokens)
			require.Equal(t, 600, usage.CacheReadInputTokens)
			require.Equal(t, 1000, usage.InputTotalTokens)
		})
	}
}
