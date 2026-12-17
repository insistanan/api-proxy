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

func TestBuildProviderRequest_AntigravityUsesTargetFormat(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	var input types.GeminiRequest
	require.NoError(t, json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"systemInstruction":{"parts":[{"text":"You are an AI agent running in OpenCode.\nKeep tools."}]}}`), &input))
	for target, path := range map[string]string{
		"gemini": "systemInstruction.parts.0.text", "claude": "system.0.text",
		"responses": "instructions", "openai": "messages.0.content",
	} {
		t.Run(target, func(t *testing.T) {
			u := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: target, ClientIdentityMode: config.ClientIdentityAntigravity}}
			req, err := buildProviderRequest(ctx, u, "https://example.test", "fixture", &input, "test", actionStreamGenerateContent)
			require.NoError(t, err)
			require.Contains(t, req.UserAgent(), "antigravity/cli/")
			require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NoError(t, req.Body.Close())
			require.Contains(t, gjson.GetBytes(body, path).String(), "<identity>")
			require.Contains(t, string(body), "Keep tools.")
			require.NotContains(t, string(body), "running in OpenCode")
			require.Equal(t, int64(len(body)), req.ContentLength)
			replay, err := req.GetBody()
			require.NoError(t, err)
			replayed, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.NoError(t, replay.Close())
			require.Equal(t, body, replayed)
		})
	}
}

func TestGeminiRequest_EmptySystemAndCacheKeepOriginalFields(t *testing.T) {
	for _, raw := range []string{
		`{"cachedContent":null,"systemInstruction":null}`,
		`{"cached_content":"","system_instruction":null}`,
	} {
		var input types.GeminiRequest
		require.NoError(t, json.Unmarshal([]byte(raw), &input))
		require.Nil(t, input.SystemInstruction)
		require.Empty(t, input.CachedContent)
		require.Equal(t, raw, string(input.RawJSON))
	}
}

func TestGeminiRequest_RejectsAmbiguousSystemAndCache(t *testing.T) {
	for _, body := range []string{
		`{"systemInstruction":null,"system_instruction":{"parts":[]}}`,
		`{"system_instruction":null,"systemInstruction":null}`,
		`{"cachedContent":"","cached_content":"cachedContents/test"}`,
		`{"cached_content":null,"cachedContent":"cachedContents/test"}`,
		`{"cachedContent":null,"cachedContent":"cachedContents/test"}`,
		`{"system_instruction":{},"system_instruction":null}`,
	} {
		var input types.GeminiRequest
		require.Error(t, json.Unmarshal([]byte(body), &input), body)
	}
}

func TestBuildProviderRequest_AntigravityGeminiCacheAndAliases(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	u := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ClientIdentityMode: config.ClientIdentityAntigravity}}
	for _, field := range []string{"cachedContent", "cached_content"} {
		raw := []byte(`{ "` + field + `":"cachedContents/test", "contents":[{"parts":[{"text":"hello"}]}] }`)
		var input types.GeminiRequest
		require.NoError(t, json.Unmarshal(raw, &input))
		u.ServiceType = "gemini"
		req, err := buildProviderRequest(ctx, u, "https://example.test", "fixture", &input, "test", actionGenerateContent)
		require.NoError(t, err)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NoError(t, req.Body.Close())
		require.Equal(t, raw, body)
		require.Contains(t, req.UserAgent(), "antigravity/cli/")
		u.ServiceType = "responses"
		_, err = buildProviderRequest(ctx, u, "https://example.test", "fixture", &input, "test", actionGenerateContent)
		require.True(t, types.IsUnsupportedProtocol(err))
	}
	var input types.GeminiRequest
	require.NoError(t, json.Unmarshal([]byte(`{"system_instruction":{"parts":[{"text":"You are OpenCode. Keep tools."}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), &input))
	u.ServiceType = "responses"
	req, err := buildProviderRequest(ctx, u, "https://example.test", "fixture", &input, "test", actionGenerateContent)
	require.NoError(t, err)
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.NoError(t, req.Body.Close())
	require.Contains(t, gjson.GetBytes(body, "instructions").String(), "</identity>\nYou are an AI agent. Keep tools.")
}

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
