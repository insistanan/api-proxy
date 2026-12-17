package proxycore

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
)

func TestUpstreamAttempt_AntigravityKeepsVersionAndClientCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		ServiceType: "responses", ClientIdentityMode: config.ClientIdentityAntigravity, StreamMode: "stream",
	}}
	attempt := UpstreamAttempt{
		Context: newAttemptTestContext(ctx), Kind: "responses", APIType: "responses", SkipVisionLayer: true,
		BuildRequest: func(*ProxyContext, *config.UpstreamConfig, string) (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/responses", nil)
			require.NoError(t, err)
			body, err := upstreamreq.ApplyDisguisedIdentity(req, []byte(`{"input":"hello"}`), upstreamreq.IdentityKindAntigravity, upstreamreq.BodyFormatResponses, false)
			require.NoError(t, err)
			upstreamreq.SetReplayableBody(req, body)
			return req, nil
		},
	}
	req, stage, err := attempt.buildPreparedAttemptRequest(up, "fixture")
	require.NoError(t, err, stage)
	defer req.Body.Close()
	require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
	require.NotZero(t, upstreamreq.AntigravityVersionFromContext(req.Context()))
	require.Zero(t, upstreamreq.AntigravityVersionFromContext(attempt.Context.Request.Context()))
	cancel()
	require.ErrorIs(t, req.Context().Err(), context.Canceled)
}

func TestInferenceModes_InheritSkipsBody(t *testing.T) {
	for _, service := range []string{"responses", "claude", "gemini", "openai"} {
		up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: service}, UpstreamReasoning: config.UpstreamReasoning{GPTFastMode: "inherit", ClaudeFastMode: "inherit"}}
		original := &countedResponseBody{Reader: strings.NewReader("unread")}
		req := &http.Request{Body: original}
		require.NoError(t, applyUpstreamInferenceModes(req, up))
		require.Same(t, original, req.Body)
		require.Zero(t, original.readBytes)
		require.False(t, original.closed)
	}
}

func TestInferenceModes_ClaudeBetaAndReplay(t *testing.T) {
	const beta = "fast-mode-2026-02-01"
	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "claude"}}
	req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/messages", nil)
	require.NoError(t, err)
	original := &countedResponseBody{Reader: strings.NewReader(`{"speed":"fast","speed":"standard","messages":[],"n":9007199254740993}`)}
	req.Body = original
	req.Header.Add("Anthropic-Beta", "other, "+beta)
	req.Header.Add("Anthropic-Beta", strings.ToUpper(beta)+", second")
	req.Header.Set("Content-Length", "1")
	for _, mode := range []string{"on", "on", "off", "off"} {
		up.ClaudeFastMode = mode
		require.NoError(t, applyUpstreamInferenceModes(req, up))
		require.True(t, original.closed)
		body, err := upstreamreq.ReadBufferedBody(req)
		require.NoError(t, err)
		require.Equal(t, int64(len(body)), req.ContentLength)
		require.Empty(t, req.Header.Get("Content-Length"))
		replay, err := req.GetBody()
		require.NoError(t, err)
		got, err := io.ReadAll(replay)
		require.NoError(t, err)
		require.NoError(t, replay.Close())
		require.Equal(t, body, got)
		require.Equal(t, "9007199254740993", gjson.GetBytes(got, "n").Raw)
		if mode == "on" {
			require.Equal(t, 1, strings.Count(string(got), `"speed"`))
			require.Equal(t, "fast", gjson.GetBytes(got, "speed").Str)
			require.Equal(t, []string{"other,second," + beta}, req.Header.Values("Anthropic-Beta"))
		} else {
			require.False(t, gjson.GetBytes(got, "speed").Exists())
			require.Equal(t, []string{"other,second"}, req.Header.Values("Anthropic-Beta"))
		}
	}
	req.Header.Set("Anthropic-Beta", beta)
	require.NoError(t, applyUpstreamInferenceModes(req, up))
	require.NotContains(t, req.Header, "Anthropic-Beta")
	require.NoError(t, req.Body.Close())
}

func TestInferenceModes_CandidateAndCompaction(t *testing.T) {
	h := newCompatRetryHarness(t)
	up := &config.UpstreamConfig{
		UpstreamIdentity:  config.UpstreamIdentity{ServiceType: "responses", BaseURL: "https://example.test/custom"},
		UpstreamReasoning: config.UpstreamReasoning{ReasoningEffort: "auto", GPTFastMode: "on", PersistentMode: "on"},
	}
	for _, kind := range []string{"native", "automatic", "history", ""} {
		t.Run(kind, func(t *testing.T) {
			c := newAttemptTestContext(t.Context())
			c.State.Compaction.Kind = kind
			attempt := UpstreamAttempt{
				Context: c, Kind: "responses", APIType: "responses", Upstream: up,
				ConfigManager: h.cfgManager, EnvConfig: config.DefaultEnvConfig(), ChannelScheduler: h.channelScheduler,
				BuildRequest: func(_ *ProxyContext, candidate *config.UpstreamConfig, _ string) (*http.Request, error) {
					return http.NewRequest(http.MethodPost, candidate.BaseURL, strings.NewReader(`{"model":"m","input":"hello"}`))
				},
			}
			candidate := attempt.prepareCandidateUpstream(up.BaseURL, upstreamCapabilityState{})
			req, stage, err := attempt.buildPreparedAttemptRequest(candidate, "fixture")
			require.NoError(t, err, stage)
			defer req.Body.Close()
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "auto", up.ReasoningEffort)
			if kind == "native" {
				require.Equal(t, "auto", candidate.ReasoningEffort)
				require.JSONEq(t, `{"model":"m","input":"hello"}`, string(body))
				return
			}
			require.Equal(t, "inherit", candidate.ReasoningEffort)
			require.Equal(t, "fast", gjson.GetBytes(body, "service_tier").Str)
			require.Equal(t, "24h", gjson.GetBytes(body, "reasoning.experimental.persistent.deadline").Str)
			require.Equal(t, "clock", gjson.GetBytes(body, "tools.0.type").Str)
		})
	}
}
