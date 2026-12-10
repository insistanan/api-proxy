package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func TestQuickTestRunner_UsesRealProxyForEveryProtocol(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		var response string
		switch {
		case strings.Contains(r.URL.Path, "chat/completions"):
			response = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		case strings.Contains(r.URL.Path, "messages"):
			response = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		case strings.Contains(r.URL.Path, "responses"):
			response = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}]}}\n\n"
		case strings.Contains(r.URL.Path, "streamGenerateContent"):
			response = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}\n\n"
		case strings.Contains(r.URL.Path, "images"):
			w.Header().Set("Content-Type", "application/json")
			response = `{"data":[{"url":"https://example.com/image.png"}]}`
		case strings.Contains(r.URL.Path, "embeddings"):
			w.Header().Set("Content-Type", "application/json")
			response = `{"data":[{"index":0,"embedding":[1,0]}]}`
		case strings.Contains(r.URL.Path, "decisions"):
			w.Header().Set("Content-Type", "application/json")
			response = `{"answers":{"result":{"type":"choice","choice":"yes"}}}`
		default:
			t.Errorf("未知上游路径: %s", r.URL.Path)
		}
		_, err := w.Write([]byte(response))
		require.NoError(t, err)
	}))
	defer upstream.Close()
	r, a := newChannelAdminTestRouter(t)
	a.envCfg = config.DefaultEnvConfig()
	a.envCfg.ProxyAccessKey = "test-proxy"
	a.contentSafetyPipeline = pipeline.NewContentSafetyPipeline(a.cfgManager)
	a.engine = r
	a.setupProxyEndpoints(r)
	for _, tc := range []struct{ protocol, service, body string }{
		{"messages", "claude", `{"messages":[{"role":"user","content":"hello"}],"max_tokens":100,"stream":true}`},
		{"chat", "openai", `{"messages":[{"role":"user","content":"hello"}],"stream":true}`},
		{"responses", "responses", `{"input":"hello","stream":true}`},
		{"gemini", "gemini", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`},
		{"images", "openai", `{"prompt":"cat","n":1}`},
		{"embeddings", "openai", `{"input":["hello"]}`},
		{"decisions", "openai", `{"state":{"message":"hello"},"questions":{"result":{"type":"choice","instructions":"choose","criteria":{"yes":"yes","no":"no"}}}}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			_, err := a.cfgManager.AddChannel(tc.protocol, config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: tc.protocol, Name: tc.protocol, ServiceType: tc.service, BaseURL: upstream.URL, APIKeys: []string{"test-upstream"}}})
			require.NoError(t, err)
			kind := "message"
			if tc.protocol == "images" || tc.protocol == "embeddings" || tc.protocol == "decisions" {
				kind = tc.protocol
			}
			result, err := a.runQuickTest(context.Background(), modelcatalog.QuickTestPlan{Protocol: tc.protocol, ChannelID: tc.protocol, Model: "m"},
				modelcatalog.QuickTestInput{Kind: kind, Body: json.RawMessage(tc.body)}, nil)
			require.NoError(t, err, "%+v", result)
			require.Equal(t, "passed", result.Status)
		})
	}
}
