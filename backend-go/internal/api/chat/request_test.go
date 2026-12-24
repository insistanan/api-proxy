package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/proxycore"
)

func TestChatRequest_ImmutableAcrossCandidatesAndRewrites(t *testing.T) {
	body := []byte(`{"model":"demo","messages":[{"role":"user","content":"before"}],"stream":true,"stream_options":{"other":true},"metadata":{"channel_index":2,"purpose":"route","client":"test"},"reasoning":{"effort":"high"},"output_config":{"effort":"high"},"generationConfig":{"thinkingConfig":{"thinkingBudget":10}},"extension":9007199254740993}`)
	core := &proxycore.ProxyContext{}
	_, stream, prompts, ok := parseChatRequest(core, body)
	require.True(t, ok)
	require.True(t, stream)
	require.Equal(t, []string{"before"}, prompts)
	original, err := json.Marshal(core.State.ParsedBodyMap)
	require.NoError(t, err)
	up := &config.UpstreamConfig{}
	up.ServiceType, up.ReasoningEffort, up.DefaultModel = "openai", "auto", "mapped"
	first, err := prepareChatUpstreamBody(&core.State, body, up)
	require.NoError(t, err)
	require.Equal(t, "mapped", gjson.GetBytes(first, "model").String())
	require.False(t, gjson.GetBytes(first, "metadata.purpose").Exists())
	require.True(t, gjson.GetBytes(first, "stream_options.include_usage").Bool())
	require.Equal(t, "9007199254740993", gjson.GetBytes(first, "extension").Raw)
	second, err := prepareChatUpstreamBody(&core.State, body, &config.UpstreamConfig{})
	require.NoError(t, err)
	require.Equal(t, "demo", gjson.GetBytes(second, "model").String())
	require.Equal(t, "high", gjson.GetBytes(second, "reasoning.effort").String())
	require.Equal(t, "high", gjson.GetBytes(second, "output_config.effort").String())
	require.True(t, gjson.GetBytes(second, "generationConfig.thinkingConfig").Exists())
	after, err := json.Marshal(core.State.ParsedBodyMap)
	require.NoError(t, err)
	require.Equal(t, original, after)
	rewritten := bytes.Replace(body, []byte("before"), []byte("masked"), 1)
	third, err := prepareChatUpstreamBody(&core.State, rewritten, up)
	require.NoError(t, err)
	require.Equal(t, "masked", gjson.GetBytes(third, "messages.0.content").String())
	require.NotContains(t, string(third), "before")
}

func TestChatRequest_CompatibleEntryDoesNotRewriteWireFields(t *testing.T) {
	core := &proxycore.ProxyContext{}
	body := []byte(`{"model":"demo","stream":false,"Stream":true,"messages":[{"role":"user","Content":"hello"}]}`)
	model, stream, prompts, ok := parseChatRequest(core, body)
	require.True(t, ok)
	require.Equal(t, "demo", model)
	require.True(t, stream)
	require.Equal(t, []string{"hello"}, prompts)
	wire, err := prepareChatUpstreamBody(&core.State, body, &config.UpstreamConfig{})
	require.NoError(t, err)
	require.JSONEq(t, string(body), string(wire))
}

func TestChatBuild_UsesCurrentRetryBody(t *testing.T) {
	core := proxycore.NewProxyContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), nil)
	original := []byte(`{"model":"demo","messages":[{"role":"user","content":"before"}]}`)
	_, _, _, ok := parseChatRequest(core, original)
	require.True(t, ok)
	up := &config.UpstreamConfig{}
	up.BaseURL = "https://example.test"
	for _, content := range []string{"masked", "before"} {
		body := bytes.Replace(original, []byte("before"), []byte(content), 1)
		proxycore.RestoreRequestBody(core, body)
		req, err := buildChatUpstreamRequest(core, up, "fixture", original)
		require.NoError(t, err)
		wire, ok := upstreamreq.BufferedBytes(req)
		require.True(t, ok)
		require.Equal(t, content, gjson.GetBytes(wire, "messages.0.content").String())
		require.NoError(t, req.Body.Close())
	}
}

func BenchmarkChatRequestCandidates(b *testing.B) {
	for _, size := range []int{10 << 10, 100 << 10} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			body := []byte(`{"model":"demo","messages":[{"role":"user","content":"` + strings.Repeat("x", size) + `"}]}`)
			up := &config.UpstreamConfig{}
			b.ReportAllocs()
			for b.Loop() {
				core := &proxycore.ProxyContext{}
				if _, _, _, ok := parseChatRequest(core, body); !ok {
					b.Fatal("入口拒绝有效请求")
				}
				for range 2 {
					if _, err := prepareChatUpstreamBody(&core.State, body, up); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
