package proxycore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/middleware"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/metrics"
)

// runProxyTestEnv 提供 RunProxyRequest 特征测试所需的最小运行环境。
// 默认只装配 Messages，跨协议场景补入实际使用的指标管理器。
type runProxyTestEnv struct {
	envCfg           *config.EnvConfig
	cfgManager       *config.ConfigManager
	channelScheduler *scheduler.ChannelScheduler
	services         Services
}

func TestRunProxyRequestFiltersPrivateParams(t *testing.T) {
	env := newRunProxyTestEnv(t)
	server := newRecordingUpstreamServer(t, nil)
	addTestUpstream(t, env, "ch-0", server.URL(), "key-a")

	var receivedBody string
	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.BuildUpstreamRequest = func(c *ProxyContext, up *config.UpstreamConfig, apiKey string, bodyBytes []byte) (*http.Request, error) {
		receivedBody = string(bodyBytes)
		req, err := http.NewRequest(http.MethodPost, up.GetEffectiveBaseURL()+"/v1/test", bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-api-key", apiKey)
		return req, nil
	}

	var prepared []byte
	spec.PrepareBody = func(body []byte) []byte {
		require.NotContains(t, string(body), "_debug")
		var changed bool
		prepared, changed = RemoveEmptySignatures(body, false, "Messages")
		require.True(t, changed)
		return prepared
	}
	parse := spec.ParseRequest
	spec.ParseRequest = func(c *ProxyContext, body []byte) (string, bool, []string, bool) {
		require.Equal(t, prepared, body)
		require.NotContains(t, string(body), `"signature"`)
		require.Contains(t, string(body), `"thinking":"notes"`)
		return parse(c, body)
	}
	spec.RequestTimeoutOverride = func(body []byte) time.Duration {
		require.Equal(t, prepared, body)
		return time.Minute
	}
	inputBody := `{"model":"test-model","_internal_trace_id":"xyz-123","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"notes","signature":""}]},{"role":"user","content":"hi","_debug":true}]}`
	w := performRunProxyRequest(t, env, spec, inputBody, "test-access-key")
	require.False(t, w.Code != http.StatusOK, "期望 200，实际: %d", w.Code)
	require.Equal(t, string(prepared), receivedBody)
	assert.False(t, strings.Contains(receivedBody, "_internal_trace_id"), "上游收到的请求体仍包含 _internal_trace_id: %s", receivedBody)
	assert.False(t, strings.Contains(receivedBody, "_debug"), "上游收到的请求体仍包含 _debug: %s", receivedBody)
}

func TestRunProxyRequestMasksBeforeRoutingAndUpstreamBuild(t *testing.T) {
	env := newRunProxyTestEnv(t)
	server := newRecordingUpstreamServer(t, nil)
	addTestUpstream(t, env, "ch-0", server.URL(), "key-a")
	settings := env.cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	require.NoError(t, env.cfgManager.UpdateSettings(settings), "更新内容安全设置失败")

	var receivedBody string
	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.HookPipeline = pipeline.NewContentSafetyPipeline(env.cfgManager)
	spec.PreRoute = func(c *ProxyContext, body []byte, model string, conversationID string, startTime time.Time) bool {
		assert.False(t, strings.Contains(string(body), "13800138000") || !strings.Contains(string(body), "MASKED_PHONE_"), "路由阶段收到未脱敏请求体: %s", body)
		return false
	}
	spec.BuildUpstreamRequest = func(c *ProxyContext, up *config.UpstreamConfig, apiKey string, bodyBytes []byte) (*http.Request, error) {
		receivedBody = string(bodyBytes)
		req, err := http.NewRequest(http.MethodPost, up.GetEffectiveBaseURL()+"/v1/test", bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", apiKey)
		return req, nil
	}

	w := performRunProxyRequest(t, env, spec, `{"model":"test-model","messages":[{"role":"user","content":"phone 13800138000"}]}`, "test-access-key")
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	require.False(t, strings.Contains(receivedBody, "13800138000") || !strings.Contains(receivedBody, "MASKED_PHONE_"), "上游构建阶段收到未脱敏请求体: %s", receivedBody)
}

func TestRunProxyRequestRecordsRequestAndConversationIDs(t *testing.T) {
	env := newRunProxyTestEnv(t)
	settings := env.cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveWord.Enabled = true
	settings.ContentSafety.SensitiveWord.CustomWords = []string{"仅用于代理入口归组测试的禁词"}
	require.NoError(t, env.cfgManager.UpdateSettings(settings), "更新内容安全设置失败")

	store, err := sensitive.NewBlockedStore(filepath.Join(t.TempDir(), "blocked.db"))
	require.NoError(t, err, "创建拦截记录存储失败: %v", err)
	defer store.Close()

	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.HookPipeline = pipeline.NewContentSafetyPipelineWithRecorder(env.cfgManager, store)
	requestBody := `{"model":"test-model","conversation_id":"thread-log-test","messages":[{"role":"user","content":"包含仅用于代理入口归组测试的禁词"}]}`
	for attempt := 0; attempt < 2; attempt++ {
		response := performRunProxyRequest(t, env, spec, requestBody, "test-access-key")
		if response.Code != http.StatusForbidden {
			t.Fatalf("第 %d 次请求状态码 = %d，期望 403，响应体: %s", attempt+1, response.Code, response.Body.String())
		}
	}

	page, err := store.ListGrouped(context.Background(), sensitive.BlockedLogListOptions{Page: 1, PageSize: 20})
	require.NoError(t, err, "读取会话分组失败: %v", err)
	require.False(t, page.Total != 2 || page.TotalGroups != 1 || len(page.Groups) != 1 || page.Groups[0].Count != 2, "代理入口拦截记录未归入同一会话: %+v", page)
	group := page.Groups[0]
	require.False(t, group.ConversationID == "", "代理入口拦截记录缺少内部会话 ID")
	entries, err := store.ListGroupEntries(context.Background(), sensitive.BlockedLogListOptions{Page: 1, PageSize: 20}, group.Key)
	require.NoError(t, err, "读取会话组内明细失败: %v", err)
	require.False(t, entries.Total != 2 || len(entries.Logs) != 2, "会话组内明细数量错误: %+v", entries)
	requestIDs := make(map[string]struct{}, len(entries.Logs))
	for _, entry := range entries.Logs {
		require.False(t, entry.RequestID == "" || entry.ConversationID != group.ConversationID, "拦截记录请求或会话 ID 不完整: %+v", entry)
		requestIDs[entry.RequestID] = struct{}{}
	}
	require.Falsef(t, len(requestIDs) != 2, "两次 HTTP 请求应保留不同 requestId，实际: %+v", entries.Logs)
}

func TestRunProxyRequestLatestPromptPreviewRespectsCaptureAndMasking(t *testing.T) {
	for _, test := range []struct {
		name      string
		mode      string
		prompt    string
		preserved bool
	}{
		{name: "正文采集使用脱敏后的最新输入", mode: "bounded", prompt: "最新问题 手机号 13800138000"},
		{name: "仅元数据不生成输入摘要", mode: "metadata", prompt: "最新问题 手机号 13800138000"},
		{name: "业务编号不会被当作手机号", mode: "bounded", prompt: "最新问题 业务编号 13800138000", preserved: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := newRunProxyTestEnv(t)
			env.envCfg.EnableRequestLogs = true
			env.envCfg.LogCaptureMode = test.mode
			settings := env.cfgManager.GetSettings()
			settings.ContentSafety.Enabled = true
			settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
			settings.ContentSafety.SensitiveInfo.Enabled = true
			settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
			require.NoError(t, env.cfgManager.UpdateSettings(settings))
			rec := &specRecorder{}
			spec := rec.newSpec()
			spec.HookPipeline = pipeline.NewContentSafetyPipeline(env.cfgManager)
			var preview string
			spec.PreRoute = func(c *ProxyContext, _ []byte, _ string, _ string, _ time.Time) bool {
				preview = requestLifecycle(c).PromptPreview
				c.JSON(http.StatusOK, gin.H{"ok": true})
				return true
			}
			response := performRunProxyRequest(t, env, spec, `{"model":"test-model","messages":[{"role":"user","content":"旧问题"},{"role":"user","content":"`+test.prompt+`"}]}`, "test-access-key")
			if response.Code != http.StatusOK {
				t.Fatalf("请求失败: %d %s", response.Code, response.Body.String())
			}
			if test.mode == "metadata" {
				require.False(t, preview != "", "仅元数据模式不应记录摘要: %q", preview)
			} else if test.preserved {
				require.False(t, preview != test.prompt, "业务编号被错误脱敏: %q", preview)
			} else if !strings.HasPrefix(preview, "最新问题") || strings.Contains(preview, "13800138000") {
				t.Fatalf("摘要未使用脱敏后的最新输入: %q", preview)
			}
		})
	}
}

func TestRunProxyRequestTracksBranchesWithinOneConversation(t *testing.T) {
	env := newRunProxyTestEnv(t)
	registry := conversation.NewRegistry()
	t.Cleanup(func() { registry.Stop() })
	env.channelScheduler.SetConversationRegistry(registry)
	env.services.Conversations = registry
	server := newRecordingUpstreamServer(t, nil)
	addTestUpstream(t, env, "branch-channel", server.URL(), "key-a")
	upstreams, _, err := env.cfgManager.GetChannelConfig("messages")
	require.False(t, err != nil || len(upstreams) != 1, "读取测试渠道失败: %v", err)
	channelID := upstreams[0].ID
	rec := &specRecorder{}
	spec := rec.newSpec()
	originalHandle := spec.HandleSuccess
	var invoke func(string)
	spec.HandleSuccess = func(c *ProxyContext, response *http.Response, upstream *config.UpstreamConfig, key string, body []byte, started time.Time) (*types.Usage, error) {
		wantBranches := 1
		if c.GetHeader("Thread-Id") == "side" {
			wantBranches = 2
		}
		activity := env.channelScheduler.ActiveChannelActivity(scheduler.ChannelKindMessages, channelID)
		assert.False(t, activity.Conversations != 1 || activity.Branches != wantBranches || activity.UnidentifiedConversations != 0, "渠道并发观测错误: %+v，期望一个会话、%d 个分支", activity, wantBranches)
		if wantBranches == 1 {
			// 主线响应尚未结束时同步处理旁路，两个生命周期确定重叠，无需等待计时器。
			invoke("side")
			if got := env.channelScheduler.ActiveChannelActivity(scheduler.ChannelKindMessages, channelID); got.Branches != 1 {
				t.Errorf("旁路结束后应仅保留主线: %+v", got)
			}
		}
		return originalHandle(c, response, upstream, key, body, started)
	}
	invoke = func(thread string) {
		response := httptest.NewRecorder()
		c, _ := createProxyTestContext(response)
		c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"test-model","messages":[{"role":"user","content":"共同上下文"}]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Authorization", "Bearer test-access-key")
		c.Request.Header.Set("Session-Id", "shared-session")
		c.Request.Header.Set("Thread-Id", thread)
		c.Services = env.services
		RunProxyRequest(c, env.envCfg, env.cfgManager, env.channelScheduler, spec)
		if response.Code != http.StatusOK {
			t.Errorf("分支 %s 请求失败: %d %s", thread, response.Code, response.Body.String())
		}
	}
	invoke("main")
	if activity := env.channelScheduler.ActiveChannelActivity(scheduler.ChannelKindMessages, channelID); activity != (scheduler.ChannelActivity{}) {
		t.Fatalf("请求结束后未清空并发: %+v", activity)
	}
}

func newRunProxyTestEnv(t *testing.T, extraKinds ...scheduler.ChannelKind) *runProxyTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfgManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { _ = cfgManager.Close() })

	managers := map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindMessages: metrics.NewMetricsManager()}
	for _, kind := range extraKinds {
		managers[kind] = metrics.NewMetricsManager()
	}
	channelScheduler := scheduler.NewChannelScheduler(cfgManager, managers, nil, nil)
	t.Cleanup(func() { channelScheduler.Stop() })

	return &runProxyTestEnv{
		envCfg: &config.EnvConfig{
			LogLevel:              "error",
			MaxRequestBodySize:    50 * 1024 * 1024,
			RequestTimeout:        5000,
			ResponseHeaderTimeout: 120,
			StreamIdleTimeout:     300,
			ProxyAccessKey:        "test-access-key",
		},
		cfgManager:       cfgManager,
		channelScheduler: channelScheduler,
	}
}

// specRecorder 记录各协议阶段是否被调用，用于断言骨架的分派行为。
type specRecorder struct {
	mu            sync.Mutex
	preRouteCalls int
	parseCalls    int
	buildCalls    int
	successCalls  int
}

func (r *specRecorder) newSpec() ProtocolSpec {
	spec := ProtocolSpec{
		Kind:    scheduler.ChannelKindMessages,
		LogName: "Messages",
		ParseRequest: func(c *ProxyContext, bodyBytes []byte) (string, bool, []string, bool) {
			r.mu.Lock()
			r.parseCalls++
			r.mu.Unlock()
			var payload struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(bodyBytes, &payload); err != nil || payload.Model == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid model"})
				return "", false, nil, false
			}
			return payload.Model, false, nil, true
		},
		BuildUpstreamRequest: func(c *ProxyContext, up *config.UpstreamConfig, apiKey string, bodyBytes []byte) (*http.Request, error) {
			r.mu.Lock()
			r.buildCalls++
			r.mu.Unlock()
			req, err := http.NewRequest(http.MethodPost, up.GetEffectiveBaseURL()+"/v1/test", bytes.NewReader(bodyBytes))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-api-key", apiKey)
			return req, nil
		},
		HandleSuccess: func(c *ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, bodyBytes []byte, startTime time.Time) (*types.Usage, error) {
			r.mu.Lock()
			r.successCalls++
			r.mu.Unlock()
			defer resp.Body.Close()
			respBody, err := io.ReadAll(resp.Body)
			if err != nil {
				return nil, err
			}
			writeProxyTestData(c, http.StatusOK, "application/json", respBody)
			return &types.Usage{}, nil
		},
	}
	return spec
}

func (r *specRecorder) snapshot() (preRoute, parse, build, success int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.preRouteCalls, r.parseCalls, r.buildCalls, r.successCalls
}

func performRunProxyRequest(t *testing.T, env *runProxyTestEnv, spec ProtocolSpec, body string, accessKey string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := createProxyTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if accessKey != "" {
		req.Header.Set("Authorization", "Bearer "+accessKey)
	}
	c.Request = req
	httpContext := c.Writer.(*proxyTestResponse).c
	httpContext.Request = req
	middleware.ProxyAuthMiddleware(env.envCfg)(httpContext)
	if !httpContext.IsAborted() {
		c.Services = env.services
		RunProxyRequest(c, env.envCfg, env.cfgManager, env.channelScheduler, spec)
	}
	return w
}

func addTestUpstream(t *testing.T, env *runProxyTestEnv, name string, baseURL string, apiKey string) {
	t.Helper()
	if _, err := env.cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: name, BaseURL: baseURL, APIKeys: []string{apiKey}}}); err != nil {
		t.Fatalf("添加测试渠道失败: %v", err)
	}
}

func TestRunProxyRequestAuthFailureAbortsBeforeParse(t *testing.T) {
	env := newRunProxyTestEnv(t)
	rec := &specRecorder{}
	spec := rec.newSpec()

	w := performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "")

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("期望 401，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Invalid proxy access key") {
		t.Fatalf("期望 401 响应体包含 Invalid proxy access key，实际: %s", w.Body.String())
	}
	_, parseCalls, buildCalls, successCalls := rec.snapshot()
	require.False(t, parseCalls != 0 || buildCalls != 0 || successCalls != 0, "认证失败后不应进入任何协议阶段，parse=%d build=%d success=%d", parseCalls, buildCalls, successCalls)
}

func TestRunProxyRequestParseFailureStopsFlow(t *testing.T) {
	env := newRunProxyTestEnv(t)
	rec := &specRecorder{}
	spec := rec.newSpec()

	w := performRunProxyRequest(t, env, spec, `{}`, "test-access-key")

	if w.Code != http.StatusBadRequest {
		t.Fatalf("期望 400，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	_, parseCalls, buildCalls, successCalls := rec.snapshot()
	require.False(t, parseCalls != 1, "ParseRequest 应恰好被调用一次，实际 %d", parseCalls)
	require.False(t, buildCalls != 0 || successCalls != 0, "ParseRequest 失败后不应构建上游请求，build=%d success=%d", buildCalls, successCalls)
}

func TestLocalEmbeddingsNeverUseRemoteRoute(t *testing.T) {
	env := newRunProxyTestEnv(t)
	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.Kind = scheduler.ChannelKindEmbeddings
	spec.LogName = "Embeddings"
	calls := 0
	spec.PreRoute = func(c *ProxyContext, _ []byte, _ string, _ string, _ time.Time) bool {
		calls++
		c.JSON(200, gin.H{"local": true})
		return true
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"model":"local/example","input":"sample"}`, 200},
		{`{"model":"local/example","input":"sample","metadata":{"channel_index":0,"purpose":"quick_test"}}`, 400},
	} {
		w := performRunProxyRequest(t, env, spec, tc.body, "test-access-key")
		require.Equal(t, tc.status, w.Code, w.Body.String())
	}
	require.Equal(t, 1, calls)
	_, _, built, _ := rec.snapshot()
	require.Zero(t, built)
}

func TestRunProxyRequestPreRouteShortCircuitsDispatch(t *testing.T) {
	env := newRunProxyTestEnv(t)
	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.PreRoute = func(c *ProxyContext, body []byte, model string, conversationID string, startTime time.Time) bool {
		rec.mu.Lock()
		rec.preRouteCalls++
		rec.mu.Unlock()
		assert.False(t, model != "test-model", "PreRoute 收到的 model 应为 test-model，实际 %q", model)
		c.JSON(http.StatusAccepted, gin.H{"handled": true})
		return true
	}

	w := performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "test-access-key")

	if w.Code != http.StatusAccepted {
		t.Fatalf("期望 202，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	preRouteCalls, parseCalls, buildCalls, successCalls := rec.snapshot()
	require.False(t, preRouteCalls != 1 || parseCalls != 1, "PreRoute 应在 ParseRequest 之后调用一次，preRoute=%d parse=%d", preRouteCalls, parseCalls)
	require.False(t, buildCalls != 0 || successCalls != 0, "PreRoute 短路后不应分派上游请求，build=%d success=%d", buildCalls, successCalls)
}

func TestRunProxyRequest_ManualBindingKeepsTheSelectedChannel(t *testing.T) {
	for _, fuzzy := range []bool{false, true} {
		t.Run(fmt.Sprintf("fuzzy=%t", fuzzy), func(t *testing.T) {
			env := newRunProxyTestEnv(t)
			require.NoError(t, env.cfgManager.SetFuzzyModeForProtocol("messages", fuzzy))
			registry := conversation.NewRegistry()
			t.Cleanup(func() { registry.Stop() })
			env.channelScheduler.SetConversationRegistry(registry)
			env.services.Conversations = registry
			server := newRecordingUpstreamServer(t, nil)
			addTestUpstream(t, env, "bound", server.URL(), "bound-key")
			addTestUpstream(t, env, "default", server.URL(), "default-key")
			defaultChannel, defaultIndex, err := env.cfgManager.GetCurrentUpstreamWithIndexForModelForKind("messages", "test-model")
			require.NoError(t, err)
			require.Equal(t, "default", defaultChannel.Name)
			channels, _, err := env.cfgManager.GetChannelConfig("messages")
			require.NoError(t, err)
			boundIndex := slices.IndexFunc(channels, func(up config.UpstreamConfig) bool { return up.Name == "bound" })
			require.NotEqual(t, -1, boundIndex)

			rec := &specRecorder{}
			spec := rec.newSpec()
			base := `{"conversation_id":"manual-binding","messages":[{"role":"user","content":"继续"}],`
			body := base + `"model":"test-model"}`
			spec.PreRoute = func(c *ProxyContext, _ []byte, _, id string, _ time.Time) bool {
				_, err := registry.SetRouteOverride(c.Request.Context(), id, "messages", boundIndex, "bound", channels[boundIndex].ID)
				require.NoError(t, err)
				c.JSON(http.StatusAccepted, gin.H{"bound": true})
				return true
			}
			require.Equal(t, http.StatusAccepted, performRunProxyRequest(t, env, spec, body, "test-access-key").Code)
			spec.PreRoute = func(*ProxyContext, []byte, string, string, time.Time) bool {
				t.Fatal("已绑定的后续请求不应进入协议前置路由")
				return false
			}
			require.Equal(t, http.StatusOK, performRunProxyRequest(t, env, spec, body, "test-access-key").Code)
			for _, purpose := range []string{"", "quick_test"} {
				explicit := base + fmt.Sprintf(`"model":"test-model","metadata":{"channel_index":%d,"purpose":%q}}`, defaultIndex, purpose)
				response := performRunProxyRequest(t, env, spec, explicit, "test-access-key")
				require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "CONVERSATION_ROUTE_OVERRIDE")
			}
			require.NoError(t, env.cfgManager.EnsureFreeChannels())
			response := performRunProxyRequest(t, env, spec, base+`"model":"free"}`, "test-access-key")
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "FREE_CHANNEL_ROUTE")
			_, err = env.cfgManager.RemoveChannel("messages", boundIndex, channels[boundIndex].ID)
			require.NoError(t, err)
			response = performRunProxyRequest(t, env, spec, body, "test-access-key")
			require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "CONVERSATION_ROUTE_OVERRIDE")
			require.Equal(t, []string{"bound-key"}, server.receivedKeys())
		})
	}
}

func TestRunProxyRequestSingleChannelEndToEnd(t *testing.T) {
	env := newRunProxyTestEnv(t)
	server := newRecordingUpstreamServer(t, nil)
	addTestUpstream(t, env, "ch-0", server.URL(), "key-a")

	rec := &specRecorder{}
	spec := rec.newSpec()

	w := performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "test-access-key")

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"ok":true}` {
		t.Fatalf("期望透传上游响应体 {\"ok\":true}，实际: %s", w.Body.String())
	}
	if got := server.receivedKeys(); len(got) != 1 || got[0] != "key-a" {
		t.Fatalf("上游应收到 key-a，实际: %v", got)
	}
	_, parseCalls, buildCalls, successCalls := rec.snapshot()
	require.False(t, parseCalls != 1 || buildCalls != 1 || successCalls != 1, "单渠道成功路径各阶段应各调用一次，parse=%d build=%d success=%d", parseCalls, buildCalls, successCalls)
}

func TestRunProxyRequestMultiChannelEndToEnd(t *testing.T) {
	env := newRunProxyTestEnv(t)
	require.NoError(t, env.cfgManager.SetFuzzyModeEnabled(true))
	server := newRecordingUpstreamServer(t, nil)
	addTestUpstream(t, env, "ch-0", server.URL(), "key-a")
	addTestUpstream(t, env, "ch-1", server.URL(), "key-b")

	rec := &specRecorder{}
	spec := rec.newSpec()

	w := performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "test-access-key")

	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"ok":true}` {
		t.Fatalf("期望透传上游响应体 {\"ok\":true}，实际: %s", w.Body.String())
	}
	keys := server.receivedKeys()
	require.False(t, len(keys) != 1, "成功路径应只向上游发送一次请求，实际: %v", keys)
	require.False(t, keys[0] != "key-a" && keys[0] != "key-b", "上游收到的 key 应为配置的渠道 key，实际: %v", keys)
	_, parseCalls, buildCalls, successCalls := rec.snapshot()
	require.False(t, parseCalls != 1 || buildCalls != 1 || successCalls != 1, "多渠道成功路径各阶段应各调用一次，parse=%d build=%d success=%d", parseCalls, buildCalls, successCalls)
}

func TestRunProxyRequestUsesEntryProtocolFailover(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			env := newRunProxyTestEnv(t)
			require.NoError(t, env.cfgManager.SetFuzzyModeEnabled(!enabled))
			require.NoError(t, env.cfgManager.SetFuzzyModeForProtocol("messages", enabled))
			server := newRecordingUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-api-key") == "key-a" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"模拟第一渠道拒绝请求"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			})
			addTestUpstream(t, env, "second", server.URL(), "key-b")
			// 新渠道插入最高优先级，最后添加 first 以固定尝试顺序。
			addTestUpstream(t, env, "first", server.URL(), "key-a")
			rec := &specRecorder{}
			w := performRunProxyRequest(t, env, rec.newSpec(), `{"model":"test-model"}`, "test-access-key")
			if enabled {
				if w.Code != http.StatusOK || !slices.Contains(server.receivedKeys(), "key-b") {
					t.Fatalf("入口开关开启时应转到第二渠道，状态=%d keys=%v", w.Code, server.receivedKeys())
				}
			} else if w.Code != http.StatusBadRequest || slices.Contains(server.receivedKeys(), "key-b") {
				t.Fatalf("入口开关关闭时不能借用其他协议的开关，状态=%d keys=%v", w.Code, server.receivedKeys())
			}
		})
	}
}

func TestRunProxyRequestQuickTestBypassesModelMappingAndDefaultModel(t *testing.T) {
	env := newRunProxyTestEnv(t)
	server := newRecordingUpstreamServer(t, nil)

	if _, err := env.cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "ch-redirect", BaseURL: server.URL(), APIKeys: []string{"key-redirect"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "upstream-default-model", ModelMapping: map[string][]string{
		"*": {"upstream-mapped-model"},
	}}}); err != nil {
		t.Fatalf("添加测试渠道失败: %v", err)
	}

	var upstreamReceivedModel string
	rec := &specRecorder{}
	spec := rec.newSpec()
	spec.BuildUpstreamRequest = func(c *ProxyContext, up *config.UpstreamConfig, apiKey string, bodyBytes []byte) (*http.Request, error) {
		rec.mu.Lock()
		rec.buildCalls++
		rec.mu.Unlock()

		upstreamModel := config.ResolveUpstreamModel("user-selected-model", up)
		upstreamReceivedModel = upstreamModel

		req, err := http.NewRequest(http.MethodPost, up.GetEffectiveBaseURL()+"/v1/test", bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", apiKey)
		return req, nil
	}

	// 1. 快捷测试请求（带 metadata.purpose = quick_test 与 channel_index = 0）
	w := performRunProxyRequest(t, env, spec, `{"model":"user-selected-model","metadata":{"channel_index":0,"purpose":"quick_test"}}`, "test-access-key")
	if w.Code != http.StatusOK {
		t.Fatalf("快捷测试期望 200，实际 %d，响应体: %s", w.Code, w.Body.String())
	}
	require.False(t, upstreamReceivedModel != "user-selected-model", "快捷测试应绕过 ModelMapping 和 DefaultModel 直接使用请求模型，实际: %q", upstreamReceivedModel)

	// 2. 快捷测试请求（通过请求头 X-Proxy-Purpose = quick_test）
	wHeader := httptest.NewRecorder()
	c, _ := createProxyTestContext(wHeader)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"user-selected-model","metadata":{"channel_index":0}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-access-key")
	req.Header.Set("X-Proxy-Purpose", "quick_test")
	c.Request = req
	c.Services = env.services
	RunProxyRequest(c, env.envCfg, env.cfgManager, env.channelScheduler, spec)
	if wHeader.Code != http.StatusOK {
		t.Fatalf("请求头快捷测试期望 200，实际 %d，响应体: %s", wHeader.Code, wHeader.Body.String())
	}
	require.False(t, upstreamReceivedModel != "user-selected-model", "请求头快捷测试应绕过 ModelMapping 和 DefaultModel，实际: %q", upstreamReceivedModel)

	// 3. 非测试的指定渠道请求（正常请求仍应触发 ModelMapping / DefaultModel）
	wNormal := performRunProxyRequest(t, env, spec, `{"model":"user-selected-model","metadata":{"channel_index":0}}`, "test-access-key")
	if wNormal.Code != http.StatusOK {
		t.Fatalf("普通请求期望 200，实际 %d，响应体: %s", wNormal.Code, wNormal.Body.String())
	}
	require.False(t, upstreamReceivedModel != "upstream-default-model", "非测试请求应正常使用渠道 DefaultModel，实际: %q", upstreamReceivedModel)
}

// recordingUpstreamServer 模拟上游服务：记录收到的 x-api-key 并返回固定成功响应。
type recordingUpstreamServer struct {
	server *httptest.Server

	mu     sync.Mutex
	keys   []string
	bodies []string
}

func newRecordingUpstreamServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *recordingUpstreamServer {
	t.Helper()
	rec := &recordingUpstreamServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/test", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		key := r.Header.Get("x-api-key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		rec.keys = append(rec.keys, key)
		rec.bodies = append(rec.bodies, string(body))
		rec.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	rec.server = httptest.NewServer(mux)
	t.Cleanup(rec.server.Close)
	return rec
}

func (s *recordingUpstreamServer) URL() string {
	return s.server.URL
}

func (s *recordingUpstreamServer) receivedKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.keys...)
}
