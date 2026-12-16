package proxycore

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/streammode"
)

func TestUpstreamStreamMode_ChangesOnlyOutboundRequest(t *testing.T) {
	for _, tc := range []struct {
		protocol, mode, url, wantPath string
		want                          bool
	}{
		{"openai", "stream", "https://example.test/v1/chat/completions", "/v1/chat/completions", true},
		{"claude", "non_stream", "https://example.test/v1/messages", "/v1/messages", false},
		{"responses", "stream", "https://example.test/v1/responses", "/v1/responses", true},
		{"gemini", "stream", "https://example.test/v1beta/models/m:generateContent?key=fixture", "/v1beta/models/m:streamGenerateContent", true},
		{"gemini", "non_stream", "https://example.test/v1beta/models/m:streamGenerateContent?key=fixture&alt=sse", "/v1beta/models/m:generateContent", false},
	} {
		t.Run(tc.protocol+tc.mode, func(t *testing.T) {
			original := `{"model":"m","stream":true,"messages":[],"stream_options":{"include_usage":true}}`
			up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: tc.protocol, StreamMode: tc.mode}}
			req, err := http.NewRequest(http.MethodPost, tc.url, strings.NewReader(original))
			require.NoError(t, err)
			require.NoError(t, applyUpstreamStreamMode(req, up))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, int64(len(body)), req.ContentLength)
			replay, err := req.GetBody()
			require.NoError(t, err)
			defer replay.Close()
			replayed, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.Equal(t, body, replayed)
			require.Equal(t, tc.wantPath, req.URL.Path)
			if tc.protocol == "gemini" {
				require.False(t, gjson.GetBytes(body, "stream").Exists())
				require.Equal(t, "fixture", req.URL.Query().Get("key"))
				if tc.want {
					require.Equal(t, "sse", req.URL.Query().Get("alt"))
				} else {
					require.Empty(t, req.URL.Query().Get("alt"))
				}
			} else {
				require.Equal(t, tc.want, gjson.GetBytes(body, "stream").Bool())
			}
		})
	}
	req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/responses/compact", strings.NewReader(`{"model":"m"}`))
	require.NoError(t, err)
	require.NoError(t, applyUpstreamStreamMode(req, &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{StreamMode: "stream"}}))
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"m"}`, string(body))
}

func TestUpstreamStreamMode_DefaultAndMatchingModePreserveBodies(t *testing.T) {
	for _, mode := range []string{"", "inherit", "stream", "non_stream"} {
		t.Run(mode, func(t *testing.T) {
			up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "openai", StreamMode: mode}}
			req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/chat/completions", strings.NewReader(`{"stream":true,"extension":9007199254740993}`))
			require.NoError(t, err)
			if mode == "" || mode == "inherit" {
				req.Body = &countedResponseBody{Reader: strings.NewReader(`{"stream":true,"extension":9007199254740993}`)}
				original := req.Body
				require.NoError(t, applyUpstreamStreamMode(req, up))
				require.Same(t, original, req.Body)
			}
			original := &countedResponseBody{Reader: strings.NewReader("unread payload")}
			resp := &http.Response{Request: req, Body: original, Header: http.Header{"Content-Type": {"original"}}}
			require.NoError(t, adaptUpstreamStreamMode(context.Background(), resp, up, mode != "non_stream", 1<<20))
			require.Same(t, original, resp.Body)
			require.False(t, original.closed)
			require.Equal(t, "original", resp.Header.Get("Content-Type"))
		})
	}
}

func TestUpstreamStreamMode_AdaptsCompressedBodyAndClosesOriginal(t *testing.T) {
	jsonBody := `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":10}}`
	for _, mode := range []string{"stream", "non_stream"} {
		t.Run(mode, func(t *testing.T) {
			body := []byte(jsonBody)
			if mode == "stream" {
				var err error
				body, err = streammode.ResponseJSONToSSE("claude", body)
				require.NoError(t, err)
			}
			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			_, err := writer.Write(body)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			original := &countedResponseBody{Reader: &compressed}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.test/v1/messages", nil)
			require.NoError(t, err)
			resp := &http.Response{Body: original, Request: req, Header: http.Header{"Content-Encoding": {"gzip"}, "Content-Length": {"999"}}, ContentLength: 999}
			up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "claude", StreamMode: mode}}
			requested := mode == "non_stream"
			ctx, observer := codec.WithResponseModelObserver(t.Context(), up.ServiceType, mode == "stream")
			require.NoError(t, adaptUpstreamStreamMode(ctx, resp, up, requested, 1<<20))
			model, conflict := observer.Snapshot()
			require.Equal(t, "m", model)
			require.False(t, conflict)
			require.True(t, original.closed)
			require.Empty(t, resp.Header.Get("Content-Encoding"))
			require.Empty(t, resp.Header.Get("Content-Length"))
			result, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			if requested {
				require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
				require.Contains(t, string(result), "text_delta")
			} else {
				require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
				require.JSONEq(t, jsonBody, string(result))
			}
		})
	}
}
