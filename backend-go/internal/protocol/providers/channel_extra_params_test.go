package providers

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/config"
)

func TestBuildRequestAppliesChannelExtraParams(t *testing.T) {
	upstream := &config.UpstreamConfig{
		UpstreamIdentity:    config.UpstreamIdentity{BaseURL: "https://upstream.example.com"},
		UpstreamReasoning:   config.UpstreamReasoning{DisablePromptCacheInjection: true},
		UpstreamExtraParams: config.UpstreamExtraParams{ExtraParams: map[string]string{"top_k": "5", "metadata.tag": "gw"}},
	}
	outcome, err := (&ClaudeProvider{}).BuildRequest(RequestInput{
		Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages",
		Body: []byte(`{"model":"m","max_tokens":8,"top_k":1,"messages":[{"role":"user","content":"hi"}]}`),
	}, upstream, "sk-test")
	require.NoError(t, err)
	body := assertRequestBodyReplay(t, outcome.Request)
	require.Equal(t, int64(5), gjson.GetBytes(body, "top_k").Int())
	require.Equal(t, "gw", gjson.GetBytes(body, "metadata.tag").String())
	require.Equal(t, outcome.OriginalBody, body, "日志与重试正文必须是最终正文")
}

func TestBuildRequestExtraParamsAfterReasoningOverride(t *testing.T) {
	upstream := &config.UpstreamConfig{
		UpstreamIdentity:    config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "claude"},
		UpstreamReasoning:   config.UpstreamReasoning{DisablePromptCacheInjection: true, ReasoningEffort: "low"},
		UpstreamExtraParams: config.UpstreamExtraParams{ExtraParams: map[string]string{"top_k": "5"}},
	}
	outcome, err := (&ClaudeProvider{}).BuildRequest(RequestInput{
		Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages",
		Body: []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"hi"}]}`),
	}, upstream, "sk-test")
	require.NoError(t, err)
	body := assertRequestBodyReplay(t, outcome.Request)
	require.Equal(t, int64(5), gjson.GetBytes(body, "top_k").Int())
	require.True(t, gjson.GetBytes(body, "thinking").Exists(), "思考覆盖仍然生效")
}
