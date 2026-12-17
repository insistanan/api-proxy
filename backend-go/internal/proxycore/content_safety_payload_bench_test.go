package proxycore

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/safety/pipeline"
)

const payloadEmail = "reader@example.org"

// 每次新建请求绑定，分别取入口 Hook 与发送前的正文。还原和重放只在计时外核对。
func prepareSafetyPayload(t testing.TB, p *pipeline.Pipeline, raw []byte, inject, verify bool) ([]byte, []byte) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://local.invalid/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	upstreamreq.SetReplayableBody(req, raw)
	c := NewProxyContext(req, nil)
	pipeline.AttachHookPipeline(c, p, pipeline.HookContext{APIType: "messages"})
	defer pipeline.ClearAttachedSensitiveData(c)
	if err := pipeline.RunAttachedPreRequestHooks(req.Context(), c, req, "", "messages"); err != nil {
		t.Fatal(err)
	}
	hooked, ok := pipeline.PreparedRequestBody(req)
	if !ok {
		t.Fatal("未取得入口安全检查后的正文")
	}
	RestoreRequestBody(c, hooked)
	up := &config.UpstreamConfig{
		UpstreamIdentity:  config.UpstreamIdentity{ServiceType: "claude", BaseURL: "https://upstream.invalid", ClientIdentityMode: config.ClientIdentityAPI},
		UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: !inject},
		UpstreamVision:    config.UpstreamVision{VisionCapable: true},
	}
	attempt := UpstreamAttempt{
		Context: c, Kind: scheduler.ChannelKindMessages, APIType: "Messages",
		BuildRequest: func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
			outcome, err := (&providers.ClaudeProvider{}).BuildRequest(providers.RequestInput{
				Ctx: c.Request.Context(), Method: req.Method, Path: req.URL.Path, Header: req.Header, Body: hooked,
			}, up, key)
			if err != nil {
				return nil, err
			}
			return outcome.Request, nil
		},
	}
	out, stage, err := attempt.buildPreparedAttemptRequest(up, "fixture")
	if out != nil && out.Body != nil {
		defer closeRequestBody(attempt.APIType, out)
	}
	if err != nil {
		t.Fatalf("%s 准备上游请求失败 %v", stage, err)
	}
	final, ok := upstreamreq.BufferedBytes(out)
	if !ok || out.ContentLength != int64(len(final)) {
		t.Fatal("发送前缺少完整正文或长度不符")
	}
	if verify {
		restored, err := pipeline.RestoreAttachedResponseBody(c, hooked)
		require.NoError(t, err)
		require.JSONEq(t, string(raw), string(restored))
		require.NotNil(t, out.GetBody)
		replay, err := out.GetBody()
		require.NoError(t, err)
		data, err := io.ReadAll(replay)
		require.NoError(t, replay.Close())
		require.NoError(t, err)
		require.True(t, bytes.Equal(final, data), "重放正文与首次发送不同")
	}
	return hooked, final
}

func payloadPrefix(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func BenchmarkSafetyPayload(b *testing.B) {
	const header = `{"model":"fixture", "max_tokens":256, "system":"project notes", "messages":[`
	for _, tc := range []struct {
		name     string
		step     int
		fallback bool
	}{
		{"unchanged", 0, false}, {"tail", 64, false}, {"scattered", 4, false}, {"dotted-key", 64, true},
	} {
		messages := make([]string, 64)
		for i := range messages {
			text := fmt.Sprintf("turn %02d ", i) + strings.Repeat("ordinary project history ", 96)
			if tc.step != 0 && (i+1)%tc.step == 0 {
				text += payloadEmail
			}
			messages[i] = `{"role":"user","content":"` + text + `"}`
		}
		if tc.fallback {
			messages[len(messages)-1] = `{"role":"assistant","content":[{"type":"tool_use","id":"call1","name":"lookup","input":{"a.b":"` + payloadEmail + `","a":{"b":"unchanged"}}}]}`
		}
		raw := []byte(header + strings.Join(messages, ",\n") + `]}`)
		for _, inject := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/inject=%t", tc.name, inject), func(b *testing.B) {
				p := newEmailSafetyPipeline(b)
				hooked, final := prepareSafetyPayload(b, p, raw, inject, true)
				for _, body := range [][]byte{hooked, final} {
					require.False(b, bytes.Contains(body, []byte(payloadEmail)))
					require.Equal(b, bytes.Count(raw, []byte(payloadEmail)), bytes.Count(body, []byte("MASKED_EMAIL_")))
				}
				prefix := payloadPrefix(raw, hooked)
				switch {
				case tc.fallback:
					require.False(b, bytes.HasPrefix(hooked, []byte(header)))
				case tc.step == 0:
					require.True(b, bytes.Equal(raw, hooked))
				default:
					require.Equal(b, bytes.Index(raw, []byte(payloadEmail)), prefix)
				}
				require.Equal(b, inject, bytes.Contains(final, []byte(`"cache_control"`)))
				if !inject {
					require.True(b, bytes.Equal(hooked, final))
				}
				b.SetBytes(int64(len(raw)))
				b.ReportAllocs()
				var gotHook, gotFinal []byte
				for b.Loop() {
					gotHook, gotFinal = prepareSafetyPayload(b, p, raw, inject, false)
				}
				require.True(b, bytes.Equal(hooked, gotHook) && bytes.Equal(final, gotFinal))
				b.ReportMetric(float64(prefix), "hook-prefix-B")
				b.ReportMetric(float64(payloadPrefix(raw, final)), "outbound-prefix-B")
			})
		}
	}
}

func TestSafetyPayload_HistoryImageReencodingKeepsMask(t *testing.T) {
	if testing.Short() {
		t.Skip("生成并压缩大尺寸历史图片")
	}
	imageMessage := gjson.GetBytes(historyImageBody(t), "messages.0").Raw
	raw := []byte(`{"model":"fixture", "messages":[` + imageMessage + `,{"role":"user","content":"` + payloadEmail + `"}]}`)
	hooked, final := prepareSafetyPayload(t, newEmailSafetyPipeline(t), raw, false, true)
	masked := gjson.GetBytes(hooked, "messages.1.content").String()
	require.True(t, strings.HasPrefix(masked, "MASKED_EMAIL_"))
	require.Equal(t, masked, gjson.GetBytes(final, "messages.1.content").String())
	require.Equal(t, bytes.Index(raw, []byte(payloadEmail)), payloadPrefix(raw, hooked))
	require.Less(t, payloadPrefix(raw, final), payloadPrefix(raw, hooked))
	require.Less(t, len(final), len(hooked))
}
