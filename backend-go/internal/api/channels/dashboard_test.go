package channels

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestGetDashboard_IncludesStripThoughtSignature(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const liveIndex = 1
	cfg := config.Config{
		Settings: config.SettingsConfig{Gateway: config.DefaultGatewaySettings(), Schedules: config.DefaultScheduleSettings()},
		GeminiUpstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "removed-gemini", Name: "removed-gemini"}, UpstreamScheduling: config.UpstreamScheduling{Status: config.ChannelStatusDeleted, MaxBranchConcurrency: config.DefaultBranchConcurrency}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "gemini-test", ServiceType: "gemini", BaseURL: "https://example.com", APIKeys: []string{"test-key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: config.ChannelStatusActive, MaxConcurrency: upstreamcontrol.DefaultConcurrency, MaxBranchConcurrency: config.DefaultBranchConcurrency}, UpstreamReasoning: config.UpstreamReasoning{StripThoughtSignature: true}},
		},
		GeminiLoadBalance: "round-robin",
	}

	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	require.NoError(t, err, "序列化配置失败: %v", err)
	require.NoError(t, os.WriteFile(configFile, data, 0644), "写入配置文件失败")

	cfgManager, err := config.NewConfigManager(configFile)
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { cfgManager.Close() })

	messagesMetrics := metrics.NewMetricsManager()
	responsesMetrics := metrics.NewMetricsManager()
	geminiMetrics := metrics.NewMetricsManager()
	chatMetrics := metrics.NewMetricsManager()
	imagesMetrics := metrics.NewMetricsManager()
	t.Cleanup(func() {
		messagesMetrics.Stop()
		responsesMetrics.Stop()
		geminiMetrics.Stop()
		chatMetrics.Stop()
		imagesMetrics.Stop()
	})

	traceAffinity := session.NewTraceAffinityManager()
	urlManager := urlhealth.NewURLManager(30*time.Second, 3)
	sch := scheduler.NewChannelScheduler(cfgManager, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages:  messagesMetrics,
		scheduler.ChannelKindResponses: responsesMetrics,
		scheduler.ChannelKindGemini:    geminiMetrics,
		scheduler.ChannelKindChat:      chatMetrics,
		scheduler.ChannelKindImages:    imagesMetrics,
	}, traceAffinity, urlManager)
	t.Cleanup(sch.Stop)
	upstreams, _, err := cfgManager.GetChannelConfig("gemini")
	require.False(t, err != nil || len(upstreams) != 2, "读取渠道失败: %v", err)
	channelID := upstreams[liveIndex].ID
	finishMain := sch.TrackChannelConversation(scheduler.ChannelKindGemini, channelID, "one-conversation", "main")
	defer finishMain()
	finishSide := sch.TrackChannelConversation(scheduler.ChannelKindGemini, channelID, "one-conversation", "side")
	defer finishSide()
	finishRetry := sch.TrackChannelConversation(scheduler.ChannelKindGemini, channelID, "one-conversation", "side")
	defer finishRetry()

	r := gin.New()
	r.GET("/gemini/channels/dashboard", GetChannelDashboard(cfgManager, sch, nil, scheduler.ChannelKindGemini))

	req := httptest.NewRequest(http.MethodGet, "/gemini/channels/dashboard", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want=%d, body=%s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp struct {
		Channels []map[string]any `json:"channels"`
		Metrics  []struct {
			ChannelIndex  int  `json:"channelIndex"`
			Conversations *int `json:"activeConversations"`
			Branches      *int `json:"activeBranches"`
			Unidentified  *int `json:"unidentifiedBranchConversations"`
			Shared        []struct {
				Protocol string `json:"protocol"`
				Running  int    `json:"running"`
				Limit    int    `json:"limit"`
				Queued   int    `json:"queued"`
			} `json:"sharedConcurrency"`
		} `json:"metrics"`
		RecentActivity []metrics.ChannelRecentActivity `json:"recentActivity"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), "解析响应失败")
	require.False(t, len(resp.Channels) != 1, "channels len=%d, want=1", len(resp.Channels))
	require.Falsef(t, len(resp.Metrics) != 1 || resp.Metrics[0].Conversations == nil || resp.Metrics[0].Branches == nil || resp.Metrics[0].Unidentified == nil, "响应未包含完整的并发快照: %+v", resp.Metrics)
	require.False(t, len(resp.RecentActivity) != 1, "近期活跃度应跳过已删除渠道，得到 %d 项", len(resp.RecentActivity))
	if resp.Metrics[0].ChannelIndex != liveIndex || resp.RecentActivity[0].ChannelIndex != liveIndex {
		t.Fatalf("指标索引=%d，活跃度索引=%d，预期均为 %d", resp.Metrics[0].ChannelIndex, resp.RecentActivity[0].ChannelIndex, liveIndex)
	}
	if *resp.Metrics[0].Conversations != 1 || *resp.Metrics[0].Branches != 2 || *resp.Metrics[0].Unidentified != 0 {
		t.Fatalf("同会话两分支的重复请求不应增加并发: %+v", resp.Metrics[0])
	}
	if len(resp.Metrics[0].Shared) != 1 || resp.Metrics[0].Shared[0].Protocol != "gemini" || resp.Metrics[0].Shared[0].Limit != upstreamcontrol.DefaultConcurrency {
		t.Fatalf("仪表盘应给出共享上游组合的实时状态: %+v", resp.Metrics[0].Shared)
	}
	require.False(t, resp.Metrics[0].Shared[0].Running < 0 || resp.Metrics[0].Shared[0].Queued < 0, "共享状态计数不能为负: %+v", resp.Metrics[0].Shared)

	value, ok := resp.Channels[0]["stripThoughtSignature"]
	if !ok {
		t.Fatalf("响应缺少 stripThoughtSignature 字段: %v", resp.Channels[0])
	}
	strip, ok := value.(bool)
	require.True(t, ok, "stripThoughtSignature 类型=%T, want=bool", value)
	require.False(t, strip != true, "stripThoughtSignature=%v, want=true", strip)
}
