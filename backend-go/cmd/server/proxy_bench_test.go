package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/metrics"
)

// 本机合成上游覆盖鉴权、调度、HTTP 和流式交付；不含客户端网络、模型生成和持久化日志/会话库。
func BenchmarkLocalMessagesProxy(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	var events strings.Builder
	events.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"model\",\"content\":[],\"usage\":{\"input_tokens\":1200,\"output_tokens\":1}}}\n\n")
	events.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	for range 20 {
		events.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello 世界 hello 世界\"}}\n\n")
	}
	events.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":180}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := io.WriteString(w, events.String()); err != nil {
			b.Error(err)
		}
	}))
	defer upstream.Close()
	cm, err := config.NewConfigManager(filepath.Join(b.TempDir(), "config.json"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := cm.Close(); err != nil {
			b.Error(err)
		}
	}()
	mms := make(map[scheduler.ChannelKind]*metrics.MetricsManager)
	for _, kind := range channelAdminKinds {
		mms[kind] = metrics.NewMetricsManager()
	}
	sch := scheduler.NewChannelScheduler(cm, mms, session.NewTraceAffinityManager(), nil)
	defer sch.Stop()
	a := &app{cfgManager: cm, channelScheduler: sch, metricsByKind: mms, envCfg: config.DefaultEnvConfig()}
	a.envCfg.ProxyAccessKey = "proxy-secret"
	a.contentSafetyPipeline = pipeline.NewContentSafetyPipeline(cm)
	_, err = cm.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		Name: "bench", ServiceType: "claude", BaseURL: upstream.URL, APIKeys: []string{"upstream-key"},
	}})
	if err != nil {
		b.Fatal(err)
	}
	router := gin.New()
	a.setupProxyEndpoints(router)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"model","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("x-api-key", "proxy-secret")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "message_stop") {
			b.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	}
}
