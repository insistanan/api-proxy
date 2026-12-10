package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestBuildProviderRequest_ClaudeOutputBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params map[string]string
		want   int64
	}{
		{"default", nil, 65536},
		{"channel", map[string]string{"max_tokens": "8192"}, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			upstream := &config.UpstreamConfig{
				UpstreamIdentity:    config.UpstreamIdentity{ServiceType: "claude"},
				UpstreamExtraParams: config.UpstreamExtraParams{ExtraParams: tc.params},
			}
			request, err := buildProviderRequest(ctx, upstream, "https://example.test", "key",
				&types.GeminiRequest{GenerationConfig: &types.GeminiGenerationConfig{
					ThinkingConfig: &types.GeminiThinkingConfig{ThinkingLevel: "high"},
				}}, "deepseek", actionGenerateContent)
			require.NoError(t, err)
			defer request.Body.Close()
			body, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			require.Equal(t, tc.want, gjson.GetBytes(body, "max_tokens").Int())
			thinking := gjson.GetBytes(body, "thinking.budget_tokens").Int()
			require.GreaterOrEqual(t, thinking, int64(1024))
			require.Less(t, thinking, tc.want)
		})
	}
}
