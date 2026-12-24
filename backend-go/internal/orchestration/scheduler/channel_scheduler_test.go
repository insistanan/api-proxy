package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestInitializeProfiles_RejectsMissingProtocolMetrics(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	managers := make(map[ChannelKind]*metrics.MetricsManager)
	for _, kind := range ChannelKinds() {
		if kind != ChannelKindDecisions {
			managers[kind] = metrics.NewMetricsManager()
		}
	}
	sch := NewChannelScheduler(manager, managers, nil, nil)
	t.Cleanup(func() { sch.Stop() })
	sch.SetProfileManager(metrics.NewProfileManager())
	require.ErrorContains(t, sch.InitializeProfiles(), "decisions")
	sch.metricsManagers[ChannelKindDecisions] = metrics.NewMetricsManager()
	require.NoError(t, sch.InitializeProfiles())
}

func TestActiveChannelConversationsDeduplicatesUntilLastRequestEnds(t *testing.T) {
	s := &ChannelScheduler{}
	finishFirst := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "")
	finishParallel := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "")
	finishSecond := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-2", "")
	finishChat := s.TrackChannelConversation(ChannelKindChat, "channel-a", "conversation-1", "")
	defer finishChat()

	if count := s.ActiveChannelActivity(ChannelKindResponses, "channel-a").Conversations; count != 2 {
		t.Fatalf("独立对话数 = %d，预期 2", count)
	}
	finishFirst()
	finishFirst()
	finishSecond()
	if count := s.ActiveChannelActivity(ChannelKindResponses, "channel-a").Conversations; count != 1 {
		t.Fatalf("同一对话仍有请求时计数 = %d，预期 1", count)
	}
	finishParallel()
	if count := s.ActiveChannelActivity(ChannelKindResponses, "channel-a").Conversations; count != 0 {
		t.Fatalf("全部请求结束后计数 = %d，预期 0", count)
	}
	if count := s.ActiveChannelActivity(ChannelKindChat, "channel-a").Conversations; count != 1 {
		t.Fatalf("其他协议渠道计数 = %d，预期 1", count)
	}
}

func TestActiveChannelActivityCountsBranchesAndReleasesReferences(t *testing.T) {
	s := &ChannelScheduler{}
	finishMain := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "main")
	finishParallel := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "main")
	finishSide := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "side")
	finishNested := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "side-child")
	finishOther := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-2", "main")
	finishOtherChannel := s.TrackChannelConversation(ChannelKindResponses, "channel-b", "conversation-1", "main")
	defer finishOtherChannel()
	require.Equal(t, ChannelActivity{Conversations: 2, Branches: 4}, s.ActiveChannelActivity(ChannelKindResponses, "channel-a"))
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 1}, s.ActiveChannelActivity(ChannelKindResponses, "channel-b"))
	require.Equal(t, ChannelActivity{}, s.ActiveChannelActivity(ChannelKindChat, "channel-a"))

	finishMain()
	finishMain()
	require.Equal(t, 4, s.ActiveChannelActivity(ChannelKindResponses, "channel-a").Branches)
	finishParallel()
	require.Equal(t, 3, s.ActiveChannelActivity(ChannelKindResponses, "channel-a").Branches)
	finishSide()
	finishNested()
	finishOther()
	require.Equal(t, ChannelActivity{}, s.ActiveChannelActivity(ChannelKindResponses, "channel-a"))
	require.NotContains(t, s.activeConversations, channelIdentity{kind: ChannelKindResponses, id: "channel-a"})
	finishAgain := s.TrackChannelConversation(ChannelKindResponses, "channel-a", "conversation-1", "main")
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 1}, s.ActiveChannelActivity(ChannelKindResponses, "channel-a"))
	finishAgain()
}

func TestActiveChannelActivityCountsEachUnidentifiedRequest(t *testing.T) {
	s := &ChannelScheduler{}
	finishUnknown := s.TrackChannelConversation(ChannelKindMessages, "channel-a", "conversation-1", "")
	finishParallel := s.TrackChannelConversation(ChannelKindMessages, "channel-a", "conversation-1", "")
	finishSubagent := s.TrackChannelConversation(ChannelKindMessages, "channel-a", "conversation-1", "")
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 3, UnidentifiedConversations: 1}, s.ActiveChannelActivity(ChannelKindMessages, "channel-a"))
	finishMain := s.TrackChannelConversation(ChannelKindMessages, "channel-a", "conversation-1", "main")
	finishSide := s.TrackChannelConversation(ChannelKindMessages, "channel-a", "conversation-1", "side")
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 5, UnidentifiedConversations: 1}, s.ActiveChannelActivity(ChannelKindMessages, "channel-a"))
	finishUnknown()
	finishUnknown()
	finishParallel()
	finishSubagent()
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 2}, s.ActiveChannelActivity(ChannelKindMessages, "channel-a"))
	finishMain()
	finishSide()
	require.Equal(t, ChannelActivity{}, s.ActiveChannelActivity(ChannelKindMessages, "channel-a"))
	require.Empty(t, s.activeConversations)
}

func TestAdmitChannelConversationQueuesNewBranchesAndPassesKnownBranches(t *testing.T) {
	s := &ChannelScheduler{}
	admit := func(ctx context.Context, branch string) (func(), error) {
		return s.AdmitChannelConversation(ctx, ChannelKindMessages, "channel-a", "conversation-1", branch, 2)
	}
	type admitted struct {
		release func()
		err     error
	}
	wait := func(ctx context.Context, branch string) <-chan admitted {
		result := make(chan admitted, 1)
		go func() {
			release, err := admit(ctx, branch)
			result <- admitted{release, err}
		}()
		return result
	}
	activity := func() ChannelActivity { return s.ActiveChannelActivity(ChannelKindMessages, "channel-a") }

	main, err := admit(context.Background(), "main")
	require.NoError(t, err)
	side, err := admit(context.Background(), "side")
	require.NoError(t, err)

	first := wait(context.Background(), "new-1")
	require.Eventually(t, func() bool { return activity().Queued == 1 }, time.Second, time.Millisecond)
	cancelCtx, cancel := context.WithCancel(context.Background())
	second := wait(cancelCtx, "")
	require.Eventually(t, func() bool { return activity().Queued == 2 }, time.Second, time.Millisecond)
	// 队列长度同上限，排满后才返回容量错误，供故障转移换渠道。
	_, err = admit(context.Background(), "new-3")
	require.ErrorIs(t, err, ErrBranchCapacity)
	require.NotErrorIs(t, err, ErrBranchQueueTimeout)

	// 在途分支的并行请求不排队。
	mainRetry, err := admit(context.Background(), "main")
	require.NoError(t, err)
	main()
	mainRetry()
	got := <-first
	require.NoError(t, got.err)
	require.Equal(t, ChannelActivity{Conversations: 1, Branches: 2, Queued: 1}, activity())

	// 近期发过请求的分支回来时直接放行，可暂时超过上限。
	mainAgain, err := admit(context.Background(), "main")
	require.NoError(t, err)
	require.Equal(t, 3, activity().Branches)

	cancel()
	require.ErrorIs(t, (<-second).err, context.Canceled)
	require.Zero(t, activity().Queued)

	mainAgain()
	side()
	got.release()
	require.Empty(t, s.activeConversations)
}

// createTestConfigManager 创建测试用配置管理器
func createTestConfigManager(t *testing.T, cfg config.Config) (*config.ConfigManager, func()) {
	t.Helper()
	if cfg.Settings.Gateway == (config.GatewaySettings{}) {
		cfg.Settings.Gateway = config.DefaultGatewaySettings()
	}
	cfg.Settings.Schedules = config.DefaultScheduleSettings()

	// 结构体测试配置没有经过 JSON 默认值解析，写盘前显式补齐共享并发上限。
	for _, list := range [][]config.UpstreamConfig{cfg.Upstream, cfg.ResponsesUpstream, cfg.GeminiUpstream, cfg.ChatUpstream, cfg.ImagesUpstream} {
		for index := range list {
			if list[index].MaxConcurrency == 0 {
				list[index].MaxConcurrency = upstreamcontrol.DefaultConcurrency
			}
			if list[index].MaxBranchConcurrency == 0 {
				list[index].MaxBranchConcurrency = config.DefaultBranchConcurrency
			}
		}
	}

	// 创建临时目录
	tmpDir, err := os.MkdirTemp("", "scheduler-test-*")
	require.NoError(t, err, "创建临时目录失败: %v", err)

	// 创建临时配置文件
	configFile := filepath.Join(tmpDir, "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("序列化配置失败: %v", err)
	}

	if err := os.WriteFile(configFile, data, 0644); err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("写入配置文件失败: %v", err)
	}

	// 创建配置管理器
	cfgManager, err := config.NewConfigManager(configFile)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("创建配置管理器失败: %v", err)
	}

	cleanup := func() {
		cfgManager.Close()
		os.RemoveAll(tmpDir)
	}

	return cfgManager, cleanup
}

// createTestScheduler 创建测试用调度器
func createTestScheduler(t *testing.T, cfg config.Config) (*ChannelScheduler, func()) {
	t.Helper()

	cfgManager, cleanup := createTestConfigManager(t, cfg)
	messagesMetrics := metrics.NewMetricsManager()
	responsesMetrics := metrics.NewMetricsManager()
	geminiMetrics := metrics.NewMetricsManager()
	chatMetrics := metrics.NewMetricsManager()
	imagesMetrics := metrics.NewMetricsManager()
	traceAffinity := session.NewTraceAffinityManager()
	urlManager := urlhealth.NewURLManager(30*time.Second, 3)

	scheduler := NewChannelScheduler(cfgManager, map[ChannelKind]*metrics.MetricsManager{
		ChannelKindMessages:  messagesMetrics,
		ChannelKindResponses: responsesMetrics,
		ChannelKindGemini:    geminiMetrics,
		ChannelKindChat:      chatMetrics,
		ChannelKindImages:    imagesMetrics,
	}, traceAffinity, urlManager)

	return scheduler, func() {
		scheduler.Stop()
		cleanup()
	}
}

func TestSelectChannel_DisabledConnectionsNeverBecomeCandidates(t *testing.T) {
	for _, disable := range []string{"url", "key"} {
		t.Run(disable, func(t *testing.T) {
			identity := config.UpstreamIdentity{Name: "disabled", BaseURL: "https://disabled.example.com", APIKeys: []string{"key"}}
			if disable == "url" {
				identity.DisabledBaseURLs = []string{identity.BaseURL}
			} else {
				identity.DisabledAPIKeys = []string{"key"}
			}
			s, cleanup := createTestScheduler(t, config.Config{Upstream: []config.UpstreamConfig{
				{UpstreamIdentity: identity, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
				{UpstreamIdentity: config.UpstreamIdentity{Name: "enabled", BaseURL: "https://enabled.example.com", APIKeys: []string{"key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2}},
			}})
			defer cleanup()
			channels := s.getActiveChannels(ChannelKindMessages)
			for _, ch := range channels {
				require.False(t, ch.Name == "disabled" && canSelectChannel(ch, nil), "禁用项仍可参与正常选择或恢复探测")
			}
			selected := s.selectPriorityChannel(channels, nil, ChannelKindMessages, s.MetricsManager(ChannelKindMessages))
			require.False(t, selected == nil || selected.Upstream.Name != "enabled", "没有跳过全禁用渠道")
		})
	}
}

func TestChannelSelectionKeepsCandidateSnapshot(t *testing.T) {
	s, cleanup := createTestScheduler(t, config.Config{
		Upstream: []config.UpstreamConfig{{UpstreamIdentity: config.UpstreamIdentity{Name: "before", BaseURL: "https://before.example.com", APIKeys: []string{"before-key"}}}},
	})
	defer cleanup()

	candidates := s.getActiveChannels(ChannelKindMessages)
	name := "after"
	baseURL := "https://after.example.com"
	keys := []string{"after-key"}
	if _, err := s.configManager.UpdateChannel("messages", 0, config.UpstreamUpdate{UpstreamUpdateIdentity: config.UpstreamUpdateIdentity{Name: &name, BaseURL: &baseURL, APIKeys: keys}}); err != nil {
		t.Fatalf("更新渠道失败: %v", err)
	}

	selectFrom := func(channels []ChannelInfo) *config.UpstreamConfig {
		t.Helper()
		result := s.selectPriorityChannel(channels, nil, ChannelKindMessages, s.MetricsManager(ChannelKindMessages))
		require.False(t, result == nil || result.Upstream == nil, "预期选中渠道")
		return result.Upstream
	}
	previous := selectFrom(candidates)
	require.False(t, previous.Name != "before" || previous.BaseURL != "https://before.example.com" || previous.APIKeys[0] != "before-key", "同轮选渠混入新配置: %+v", previous)
	current := selectFrom(s.getActiveChannels(ChannelKindMessages))
	require.False(t, current.Name != name || current.BaseURL != baseURL || current.APIKeys[0] != keys[0], "新一轮未读取最新配置: %+v", current)
	current.APIKeys[0] = "local-change"
	if next := selectFrom(s.getActiveChannels(ChannelKindMessages)); next.APIKeys[0] != keys[0] {
		t.Fatal("候选快照修改污染了配置")
	}
}

// 促销只临时优先，不健康时仍被过滤。
func TestUnhealthyPromotedChannelIsSkipped(t *testing.T) {
	// 设置促销截止时间为 5 分钟后
	promotionUntil := time.Now().Add(5 * time.Minute)

	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "normal-channel", BaseURL: "https://normal.example.com", APIKeys: []string{"sk-normal-key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "promoted-channel", BaseURL: "https://promoted.example.com", APIKeys: []string{"sk-promoted-key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2, PromotionUntil: &promotionUntil}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	// 模拟促销渠道之前有高失败率（使其不健康）
	metricsManager := scheduler.MetricsManager(ChannelKindMessages)
	for i := 0; i < 10; i++ {
		metricsManager.RecordFailure("https://promoted.example.com", "sk-promoted-key", 1)
	}

	// 验证促销渠道确实不健康
	isHealthy := metricsManager.IsChannelHealthyWithKeys("https://promoted.example.com", []string{"sk-promoted-key"}, 1)
	require.False(t, isHealthy, "促销渠道应该被标记为不健康")

	// 不健康的促销渠道不能抢占健康的普通渠道。
	result, err := scheduler.SelectChannel(context.Background(), "test-user", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "选择渠道失败: %v", err)

	assert.False(t, result.ChannelIndex != 0, "期望按配置顺序选择渠道 (index=0)，实际选择了 index=%d", result.ChannelIndex)

	assert.False(t, result.Reason != "priority_order", "期望选择原因为 priority_order，实际为 %s", result.Reason)

	assert.False(t, result.Upstream.Name != "normal-channel", "期望选择 normal-channel，实际选择了 %s", result.Upstream.Name)
}

// 健康促销临时优先于配置顺序与 Trace 亲和。
func TestSelectChannel_HealthyPromotionPrecedesConfigOrderAndAffinity(t *testing.T) {
	promotionUntil := time.Now().Add(5 * time.Minute)
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "affinity-channel", BaseURL: "https://affinity.example.com", APIKeys: []string{"sk-affinity"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "promoted-channel", BaseURL: "https://promoted.example.com", APIKeys: []string{"sk-promoted"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2, PromotionUntil: &promotionUntil}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	const conversationID = "promotion-before-affinity"
	scheduler.SetTraceAffinityForKind(ChannelKindMessages, conversationID, 0)

	result, err := scheduler.SelectChannel(context.Background(), conversationID, map[int]bool{}, ChannelKindMessages, "")
	require.NoError(t, err, "SelectChannel() error = %v", err)
	defer scheduler.ReleaseChannelReservation(result.Kind, result.ChannelIndex)

	require.Falsef(t, result.ChannelIndex != 1 || result.Reason != "promotion", "健康促销应临时优先，got index=%d reason=%s", result.ChannelIndex, result.Reason)
}

func TestSelectChannel_ConversationOverridePrecedesPromotion(t *testing.T) {
	promotionUntil := time.Now().Add(5 * time.Minute)
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "override-channel", Name: "override-channel", BaseURL: "https://override.example.com", APIKeys: []string{"sk-override"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "promoted-channel", BaseURL: "https://promoted.example.com", APIKeys: []string{"sk-promoted"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2, PromotionUntil: &promotionUntil}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	registry := conversation.NewRegistry()
	defer registry.Stop()
	record, observeErr := registry.ObserveRequestWithError(context.Background(), conversation.Observation{
		APIKind:        string(ChannelKindMessages),
		ConversationID: "override-before-promotion",
	})
	require.NoError(t, observeErr)
	if _, err := registry.SetRouteOverride(context.Background(), record.ID, string(ChannelKindMessages), 0, "override-channel", "override-channel"); err != nil {
		t.Fatalf("SetRouteOverride(context.Background(), ) error = %v", err)
	}
	scheduler.SetConversationRegistry(registry)

	result, err := scheduler.SelectChannel(context.Background(), record.ID, map[int]bool{}, ChannelKindMessages, "")
	require.NoError(t, err, "SelectChannel() error = %v", err)
	defer scheduler.ReleaseChannelReservation(result.Kind, result.ChannelIndex)

	require.Falsef(t, result.ChannelIndex != 0 || result.Reason != "conversation_route_override", "对话路由覆盖应优先于促销，got index=%d reason=%s", result.ChannelIndex, result.Reason)
}

// TestSelectChannel_ConfigOrderPrecedesTraceAffinity 锁定 864841f 后的调度契约：
// Trace 亲和不再改写配置顺序（生产选渠不使用亲和结果，仅会话观测保留）。
func TestSelectChannel_ConfigOrderPrecedesTraceAffinity(t *testing.T) {
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "priority-channel", BaseURL: "https://priority.example.com", APIKeys: []string{"sk-priority"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "affinity-channel", BaseURL: "https://affinity.example.com", APIKeys: []string{"sk-affinity"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	const conversationID = "affinity-without-promotion"
	scheduler.SetTraceAffinityForKind(ChannelKindMessages, conversationID, 1)

	result, err := scheduler.SelectChannel(context.Background(), conversationID, map[int]bool{}, ChannelKindMessages, "")
	require.NoError(t, err, "SelectChannel() error = %v", err)
	defer scheduler.ReleaseChannelReservation(result.Kind, result.ChannelIndex)

	require.Falsef(t, result.ChannelIndex != 0 || result.Reason != "priority_order", "配置顺序应优先于 Trace 亲和，got index=%d reason=%s", result.ChannelIndex, result.Reason)
}

func TestSchedulerScopesChannelCountAndSelectionToModelPool(t *testing.T) {
	cfg := config.Config{
		MessagePools: []config.ChannelPool{
			{ID: "sonnet", Name: "Sonnet", ModelMatcher: "sonnet", Priority: 1},
			{ID: config.DefaultChannelPoolID, Name: "兜底分组", ModelMatcher: "*", Priority: 2},
		},
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "default", Name: "default", PoolID: config.DefaultChannelPoolID, BaseURL: "https://default.example.com", APIKeys: []string{"sk-default"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "sonnet-a", Name: "sonnet-a", PoolID: "sonnet", BaseURL: "https://sonnet-a.example.com", APIKeys: []string{"sk-a"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "sonnet-b", Name: "sonnet-b", PoolID: "sonnet", BaseURL: "https://sonnet-b.example.com", APIKeys: []string{"sk-b"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 3}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "vision", Name: "vision", PoolID: "sonnet", BaseURL: "https://vision.example.com", APIKeys: []string{"sk-vision"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", ExcludeFromConversation: true}, UpstreamVision: config.UpstreamVision{VisionCapable: true}},
		},
	}
	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	if got := scheduler.GetActiveChannelCountForModel(ChannelKindMessages, "claude-sonnet-4"); got != 3 {
		t.Fatalf("sonnet channel count = %d, want 3", got)
	}
	if got := scheduler.GetActiveChannelCountForModel(ChannelKindMessages, "claude-opus-4"); got != 1 {
		t.Fatalf("default channel count = %d, want 1", got)
	}

	selected, err := scheduler.SelectChannel(context.Background(), "pool-user", map[int]bool{}, ChannelKindMessages, "claude-sonnet-4")
	require.NoError(t, err, "SelectChannel() error = %v", err)
	defer scheduler.ReleaseChannelReservation(selected.Kind, selected.ChannelIndex)
	require.False(t, selected.Upstream.PoolID != "sonnet" || selected.Upstream.ExcludeFromConversation, "selected upstream = %#v", selected.Upstream)
}

func TestMatchedGroupPrecedesFallbackGroupAndFallsBackAfterFailure(t *testing.T) {
	promotionUntil := time.Now().Add(5 * time.Minute)
	cfg := config.Config{
		MessagePools: []config.ChannelPool{
			{ID: "deepseek", Name: "DeepSeek", ModelMatcher: "deepseek", Priority: 1},
			{ID: config.DefaultChannelPoolID, Name: "兜底分组", ModelMatcher: "*", Priority: 2},
		},
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "default-promoted", Name: "default-promoted", PoolID: config.DefaultChannelPoolID, BaseURL: "https://default.example.com", APIKeys: []string{"sk-default"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2, PromotionUntil: &promotionUntil}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "deepseek-promoted", Name: "deepseek-promoted", PoolID: "deepseek", BaseURL: "https://deepseek.example.com", APIKeys: []string{"sk-deepseek"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1, PromotionUntil: &promotionUntil}},
		},
	}
	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	if got := scheduler.GetActiveChannelCountForModel(ChannelKindMessages, "deepseek-chat"); got != 2 {
		t.Fatalf("deepseek 可尝试渠道数 = %d, want 2", got)
	}

	first, err := scheduler.SelectChannel(context.Background(), "pool-user", map[int]bool{}, ChannelKindMessages, "deepseek-chat")
	require.NoError(t, err, "首次选择渠道失败: %v", err)
	require.Falsef(t, first.ChannelIndex != 1 || first.Reason != "promotion", "首次应选择命中分组渠道，got index=%d reason=%s", first.ChannelIndex, first.Reason)
	scheduler.ReleaseChannelReservation(first.Kind, first.ChannelIndex)

	second, err := scheduler.SelectChannel(context.Background(), "pool-user", map[int]bool{first.ChannelIndex: true}, ChannelKindMessages, "deepseek-chat")
	require.NoError(t, err, "命中分组渠道失败后的兜底选择失败: %v", err)
	defer scheduler.ReleaseChannelReservation(second.Kind, second.ChannelIndex)
	require.Falsef(t, second.ChannelIndex != 0 || second.Reason != "promotion", "命中分组失败后应进入兜底分组，got index=%d reason=%s", second.ChannelIndex, second.Reason)
}

func TestSchedulerUsesFallbackGroupWhenMatchedGroupHasNoActiveChannel(t *testing.T) {
	cfg := config.Config{
		MessagePools: []config.ChannelPool{
			{ID: "sonnet", Name: "Sonnet", ModelMatcher: "sonnet", Priority: 1},
			{ID: config.DefaultChannelPoolID, Name: "兜底分组", ModelMatcher: "*", Priority: 2},
		},
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{ID: "fallback", Name: "fallback", PoolID: config.DefaultChannelPoolID, BaseURL: "https://fallback.example.com", APIKeys: []string{"sk-fallback"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{ID: "sonnet", Name: "sonnet", PoolID: "sonnet", BaseURL: "https://sonnet.example.com", APIKeys: []string{"sk-sonnet"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "suspended", Priority: 1}},
		},
	}
	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	selected, err := scheduler.SelectChannel(context.Background(), "pool-user", map[int]bool{}, ChannelKindMessages, "claude-sonnet-4")
	require.NoError(t, err, "SelectChannel() error = %v", err)
	defer scheduler.ReleaseChannelReservation(selected.Kind, selected.ChannelIndex)
	require.Falsef(t, selected.ChannelIndex != 0 || selected.Upstream.PoolID != config.DefaultChannelPoolID, "selected upstream = %#v", selected.Upstream)
}

// TestUnhealthyChannelSkipped 测试不健康的渠道被跳过
func TestUnhealthyChannelSkipped(t *testing.T) {
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "unhealthy-channel", BaseURL: "https://unhealthy.example.com", APIKeys: []string{"sk-unhealthy-key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 1}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "healthy-channel", BaseURL: "https://healthy.example.com", APIKeys: []string{"sk-healthy-key"}}, UpstreamScheduling: config.UpstreamScheduling{Status: "active", Priority: 2}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	// 模拟第一个渠道不健康
	metricsManager := scheduler.MetricsManager(ChannelKindMessages)
	for i := 0; i < 10; i++ {
		metricsManager.RecordFailure("https://unhealthy.example.com", "sk-unhealthy-key", 0)
	}

	// 选择渠道 - 应该跳过不健康的渠道，选择健康的渠道
	result, err := scheduler.SelectChannel(context.Background(), "test-user", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "选择渠道失败: %v", err)

	assert.False(t, result.ChannelIndex != 1, "期望选择健康渠道 (index=1)，实际选择了 index=%d", result.ChannelIndex)

	assert.False(t, result.Upstream.Name != "healthy-channel", "期望选择 healthy-channel，实际选择了 %s", result.Upstream.Name)
}

// TestSelectChannel_DuplicatePrioritiesNormalizeToFailoverOrder
// 验证：重复优先级会被配置层归一化为严格故障转移顺序，只有当前渠道失败后才进入下一渠道。
func TestSelectChannel_DuplicatePrioritiesNormalizeToFailoverOrder(t *testing.T) {
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "provider-a", BaseURL: "https://a.example.com", APIKeys: []string{"key-a"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "provider-b", BaseURL: "https://b.example.com", APIKeys: []string{"key-b"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "provider-c", BaseURL: "https://c.example.com", APIKeys: []string{"key-c"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	// 使用不同 conversationID，避免 Trace 亲和把后续请求钉死在同一渠道
	first, err := scheduler.SelectChannel(context.Background(), "user-1", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "第一次选渠失败: %v", err)
	require.False(t, first.Permit == nil || scheduler.GetChannelInFlight(ChannelKindMessages, first.ChannelIndex) != 1, "期望第一次选渠占用 in-flight 预留")

	second, err := scheduler.SelectChannel(context.Background(), "user-2", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "第二次选渠失败: %v", err)
	require.Falsef(t, second.ChannelIndex != first.ChannelIndex, "严格优先级下应保持首选渠道，first=%d second=%d (reasons: %s, %s)",
		first.ChannelIndex, second.ChannelIndex, first.Reason, second.Reason)

	failedChannels := map[int]bool{first.ChannelIndex: true}
	third, err := scheduler.SelectChannel(context.Background(), "user-3", failedChannels, ChannelKindMessages, "")
	require.NoError(t, err, "第三次选渠失败: %v", err)
	require.False(t, third.ChannelIndex == first.ChannelIndex, "首选渠道失败后未切换，first=%d third=%d", first.ChannelIndex, third.ChannelIndex)

	scheduler.ReleaseChannelReservation(second.Kind, second.ChannelIndex)
	scheduler.ReleaseChannelReservation(third.Kind, third.ChannelIndex)
	scheduler.ReleaseChannelReservation(first.Kind, first.ChannelIndex)
	fourth, err := scheduler.SelectChannel(context.Background(), "user-4", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "第四次选渠失败: %v", err)
	require.Falsef(t, fourth.ChannelIndex != first.ChannelIndex, "恢复后期望回到首选 index=%d，实际 index=%d (reason=%s)",
		first.ChannelIndex, fourth.ChannelIndex, fourth.Reason)
}

// TestSelectChannel_ProtocolIsolation
// 验证：messages 与 responses 的在途负载彼此独立，不会互相抢占分摊结果。
func TestSelectChannel_ProtocolIsolation(t *testing.T) {
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "msg-provider-a", BaseURL: "https://a.example.com", APIKeys: []string{"key-a"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "msg-provider-b", BaseURL: "https://b.example.com", APIKeys: []string{"key-b"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
		},
		ResponsesUpstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "resp-provider-a", BaseURL: "https://ra.example.com", APIKeys: []string{"rkey-a"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "resp-provider-b", BaseURL: "https://rb.example.com", APIKeys: []string{"rkey-b"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	msg1, err := scheduler.SelectChannel(context.Background(), "msg-user-1", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "messages 选渠失败: %v", err)
	msg2, err := scheduler.SelectChannel(context.Background(), "msg-user-2", make(map[int]bool), ChannelKindMessages, "")
	require.NoError(t, err, "messages 第二次选渠失败: %v", err)
	require.False(t, msg1.ChannelIndex != msg2.ChannelIndex, "messages 严格优先级应保持首选渠道: %d != %d", msg1.ChannelIndex, msg2.ChannelIndex)

	// responses 协议有独立渠道列表与 in-flight 计数，首次选择不应被 messages 占用影响
	resp1, err := scheduler.SelectChannel(context.Background(), "resp-user-1", make(map[int]bool), ChannelKindResponses, "")
	require.NoError(t, err, "responses 选渠失败: %v", err)
	require.False(t, resp1.ChannelIndex != 0 && resp1.ChannelIndex != 1, "responses 选渠 index 非法: %d", resp1.ChannelIndex)

	// responses 也独立遵循自身严格优先级顺序
	resp2, err := scheduler.SelectChannel(context.Background(), "resp-user-2", make(map[int]bool), ChannelKindResponses, "")
	require.NoError(t, err, "responses 第二次选渠失败: %v", err)
	require.False(t, resp1.ChannelIndex != resp2.ChannelIndex, "responses 严格优先级应保持首选渠道: %d != %d", resp1.ChannelIndex, resp2.ChannelIndex)
	scheduler.ReleaseChannelReservation(msg1.Kind, msg1.ChannelIndex)
	scheduler.ReleaseChannelReservation(msg2.Kind, msg2.ChannelIndex)
	scheduler.ReleaseChannelReservation(resp1.Kind, resp1.ChannelIndex)
	scheduler.ReleaseChannelReservation(resp2.Kind, resp2.ChannelIndex)
}

// 性能画像仅观测：评分和负载差异不能改变配置优先级。
func TestSelectChannel_ProfilesDoNotReorderChannels(t *testing.T) {
	cfg := config.Config{
		Upstream: []config.UpstreamConfig{
			{UpstreamIdentity: config.UpstreamIdentity{Name: "provider-a", BaseURL: "https://a.example.com", APIKeys: []string{"key-a"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
			{UpstreamIdentity: config.UpstreamIdentity{Name: "provider-b", BaseURL: "https://b.example.com", APIKeys: []string{"key-b"}}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1, Status: "active"}},
		},
	}

	scheduler, cleanup := createTestScheduler(t, cfg)
	defer cleanup()

	pm := metrics.NewProfileManager()
	// 固定测试画像，关闭定时评分后再写入，避免后台更新干扰断言。
	pm.Stop()
	scheduler.SetProfileManager(pm)
	slow := pm.GetOrCreateProfile("https://a.example.com", []string{"key-a"}, "claude-sonnet-4", metrics.ProfileIdentity{Kind: "messages", ID: "provider-a", Index: 0})
	slow.HealthScore, slow.AvgTTFB, slow.ActiveRequests = 10, 4500, 100
	fast := pm.GetOrCreateProfile("https://b.example.com", []string{"key-b"}, "claude-sonnet-4", metrics.ProfileIdentity{Kind: "messages", ID: "provider-b", Index: 1})
	fast.HealthScore, fast.AvgTTFB, fast.ActiveRequests = 100, 100, 0

	first, err := scheduler.SelectChannel(context.Background(), "profile-user-1", make(map[int]bool), ChannelKindMessages, "claude-sonnet-4")
	require.NoError(t, err, "第一次选渠失败: %v", err)
	second, err := scheduler.SelectChannel(context.Background(), "profile-user-2", make(map[int]bool), ChannelKindMessages, "claude-sonnet-4")
	require.NoError(t, err, "第二次选渠失败: %v", err)
	require.Falsef(t, first.ChannelIndex != 0 || second.ChannelIndex != 0, "性能画像改变了配置优先级: first=%d second=%d (reasons: %s, %s)",
		first.ChannelIndex, second.ChannelIndex, first.Reason, second.Reason)
	scheduler.ReleaseChannelReservation(first.Kind, first.ChannelIndex)
	scheduler.ReleaseChannelReservation(second.Kind, second.ChannelIndex)
}

// TestChannelScheduler_StopIdempotent 验证：聚合 Stop 幂等，重复调用不 panic
// 聚合层与下属组件都支持重复停止，并等待后台任务退出。
func TestChannelScheduler_StopIdempotent(t *testing.T) {
	s, cleanup := createTestScheduler(t, config.Config{})
	defer cleanup()

	s.Stop()
	s.Stop() // 第二次调用不应 panic
}
