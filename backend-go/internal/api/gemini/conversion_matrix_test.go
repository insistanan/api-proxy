package gemini

import (
	"encoding/json"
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

func TestConversionMatrix_GeminiEntry(t *testing.T) {
	for _, target := range []string{"claude", "openai", "responses", "gemini"} {
		for _, scenario := range []struct{ name, fields string }{
			{"text", `"contents":[{"role":"user","parts":[{"text":"hello"}]}]`},
			{"tool_history", `"contents":[{"role":"user","parts":[{"text":"hello"}]},{"role":"model","parts":[{"functionCall":{"id":"c1","name":"clock","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"clock","response":{"time":"12:00"}}}]}],"tools":[{"functionDeclarations":[{"name":"clock"}]}]`},
			{"reasoning_schema", `"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":4096,"temperature":0,"topP":0,"thinkingConfig":{"thinkingLevel":"high"},"responseMimeType":"application/json","responseJsonSchema":{"type":"object","properties":{"answer":{"type":"string"}}}}`},
		} {
			t.Run(target+"/"+scenario.name, func(t *testing.T) {
				var input types.GeminiRequest
				require.NoError(t, json.Unmarshal([]byte(`{`+scenario.fields+`}`), &input))
				before, err := json.Marshal(input)
				require.NoError(t, err)
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
				upstream := &config.UpstreamConfig{
					UpstreamIdentity: config.UpstreamIdentity{ServiceType: target},
					UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{
						"alias": {"mapped-model"},
					}},
				}
				request, err := buildProviderRequest(ctx, upstream, "https://example.test", "key", &input, "alias", actionGenerateContent)
				require.NoError(t, err)
				defer request.Body.Close()
				body, err := io.ReadAll(request.Body)
				require.NoError(t, err)
				if target == "gemini" {
					require.Contains(t, request.URL.Path, "/models/mapped-model:")
				} else {
					require.Equal(t, "mapped-model", gjson.GetBytes(body, "model").String())
				}
				require.Contains(t, string(body), "hello")
				if scenario.name == "tool_history" {
					require.Contains(t, string(body), "clock")
					require.Contains(t, string(body), "12:00")
				}
				if scenario.name == "reasoning_schema" {
					require.Contains(t, string(body), "answer")
					path := "temperature"
					if target == "gemini" {
						path = "generationConfig.temperature"
					}
					require.True(t, gjson.GetBytes(body, path).Exists())
					require.Zero(t, gjson.GetBytes(body, path).Float())
				}
				after, err := json.Marshal(input)
				require.NoError(t, err)
				require.Equal(t, before, after, "候选渠道不得污染入站请求")
			})
		}
	}
}
