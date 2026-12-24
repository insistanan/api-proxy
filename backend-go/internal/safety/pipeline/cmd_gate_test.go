package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/metrics"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gateTestHarness 组装一个可运行的闸门：临时配置 + 闸门存储 + 可编程的 AI 上游。
type gateTestHarness struct {
	gate          *CmdGate
	cfgManager    *config.ConfigManager
	store         *sensitive.GateStore
	recorder      *gateTestRecorder
	aiVerdict     atomic.Value // string：AI 上游下一次返回的 verdict
	aiUnavailable atomic.Bool  // true 时 AI 上游返回 500
	aiCalls       atomic.Int32 // AI 上游累计被调用的次数（去重断言用）
}

type gateTestRecorder struct {
	entries []sensitive.BlockedLog
}

func (r *gateTestRecorder) Record(_ context.Context, entry sensitive.BlockedLog) (sensitive.BlockedLog, error) {
	r.entries = append(r.entries, entry)
	return entry, nil
}

func newGateTestHarness(t *testing.T, waitSeconds int) *gateTestHarness {
	t.Helper()
	cfgManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { _ = cfgManager.Close() })
	settings := cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.DangerousCmd.Enabled = true
	settings.ContentSafety.DangerousCmd.EnabledRules = allDangerousCmdRulesForTest()
	settings.ContentSafety.DangerousCmd.AIGate.Enabled = true
	settings.ContentSafety.DangerousCmd.AIGate.WaitSeconds = waitSeconds
	require.NoError(t, cfgManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}), "启用闸门配置失败")

	store, err := sensitive.NewGateStore(filepath.Join(t.TempDir(), "gate.db"))
	require.NoError(t, err, "创建闸门存储失败: %v", err)
	t.Cleanup(func() { _ = store.Close() })

	harness := &gateTestHarness{
		cfgManager: cfgManager,
		store:      store,
		recorder:   &gateTestRecorder{},
	}
	harness.aiVerdict.Store("block")

	aiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harness.aiCalls.Add(1)
		if harness.aiUnavailable.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
			return
		}
		verdict, _ := harness.aiVerdict.Load().(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]any{{
				"type": "text",
				"text": `{"verdict":"` + verdict + `","reason":"测试理由"}`,
			}},
		})
	}))
	t.Cleanup(aiUpstream.Close)

	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "gate-ai", Name: "gate-ai", BaseURL: aiUpstream.URL, APIKeys: []string{"sk-gate"}, ServiceType: "claude"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "gate-model"}}); err != nil {
		t.Fatalf("添加 AI 渠道失败: %v", err)
	}

	// Caller 的 metrics 记账依赖真实 scheduler（方法内部直接解引用），
	// 与 content_safety_integration_test 的构造方式一致。
	metricsManagers := []*metrics.MetricsManager{
		metrics.NewMetricsManager(), metrics.NewMetricsManager(), metrics.NewMetricsManager(),
		metrics.NewMetricsManager(), metrics.NewMetricsManager(),
		metrics.NewMetricsManager(), metrics.NewMetricsManager(),
	}
	t.Cleanup(func() {
		for _, manager := range metricsManagers {
			manager.Stop()
		}
	})
	channelScheduler := scheduler.NewChannelScheduler(cfgManager, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages:   metricsManagers[0],
		scheduler.ChannelKindResponses:  metricsManagers[1],
		scheduler.ChannelKindGemini:     metricsManagers[2],
		scheduler.ChannelKindChat:       metricsManagers[3],
		scheduler.ChannelKindImages:     metricsManagers[4],
		scheduler.ChannelKindEmbeddings: metricsManagers[5],
		scheduler.ChannelKindDecisions:  metricsManagers[6],
	}, nil, nil)
	caller := &llmgate.Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: channelScheduler}
	harness.gate = NewCmdGate(cfgManager, caller, store, harness.recorder)
	return harness
}

func (h *gateTestHarness) match() sensitive.CommandMatch {
	return sensitive.CommandMatch{
		Rule: "destructive", Command: "rm -rf /", Context: "tool", ToolName: "Bash",
		ExecutionContext: `{"command":"rm -rf /","cwd":"/workspace"}`,
	}
}

func (h *gateTestHarness) metadata() HookContext {
	return HookContext{APIType: "messages", Model: "test-model", RequestID: "req-1", ConversationID: "conv-1"}
}

// TestGateAIBlockThenUserAllows AI 判危险 → 用户放行 → 仅同会话同命令和上下文复用决定。
func TestGateAIBlockThenUserAllows(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("block")

	resultCh := make(chan GateVerdict, 1)
	go func() {
		resultCh <- h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	}()

	// 等 pending 出现（说明请求已挂起在等待用户）。
	var pendingID int64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pending, err := h.gate.ListPending()
		require.NoError(t, err, "查询待确认列表失败: %v", err)
		if len(pending) == 1 {
			pendingID = pending[0].ID
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.False(t, pendingID == 0, "3 秒内未出现待确认记录")

	decided, ok, err := h.gate.Decide(pendingID, "allow")
	require.False(t, err != nil || !ok, "用户放行失败: ok=%v err=%v", ok, err)
	require.False(t, decided.Status != "allowed", "pending 状态应为 allowed，实际 %s", decided.Status)

	verdict := <-resultCh
	require.True(t, verdict.Allow, "用户已放行，整体应放行: %+v", verdict)

	// 同会话中完全相同的命令和上下文直接复用人工决定。
	h.aiVerdict.Store("block") // 即使 AI 再判危险也轮不到它
	again := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.False(t, !again.Allow || again.Reason != "会话内同命令及执行上下文已获用户放行", "同会话同命令应按人工决定放行: %+v", again)
	h.aiVerdict.Store("allow")
	changed := h.match()
	changed.ExecutionContext = `{"command":"rm -rf /","cwd":"/another-workspace"}`
	if next := h.gate.Review(context.Background(), h.metadata(), changed, nil); !next.Allow || next.AIReview == nil || next.AIReview.Reused {
		t.Fatalf("上下文变化必须重新审核: %+v", next)
	}
	if h.aiCalls.Load() != 2 {
		t.Fatalf("人工决定不能覆盖不同上下文，AI 调用次数=%d", h.aiCalls.Load())
	}
}

// TestGateAIBlockTimeoutExpired AI 判危险 → 无人处理 → 超时拦截。
// 等待窗口取配置下限 3 秒（校验范围 3-120）。
func TestGateAIBlockTimeoutExpired(t *testing.T) {
	// 夹具使用真实 httptest 端口与 SQLite，无法放进 synctest 气泡，只能真实等待配置下限 3 秒。
	if testing.Short() {
		t.Skip("慢测试：真实等待 3 秒审核窗口，-short 下跳过，全量回归执行")
	}
	h := newGateTestHarness(t, 3)
	h.aiVerdict.Store("block")

	verdict := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.False(t, verdict.Allow, "超时未放行应拦截")
	require.True(t, strings.Contains(verdict.Reason, "超时"), "拒绝理由应说明超时: %+v", verdict)
	// 拦截审计已写入。
	found := false
	for _, entry := range h.recorder.entries {
		if entry.BlockType == sensitive.BlockTypeDangerousCmdAI {
			found = true
		}
	}
	require.True(t, found, "应写入 dangerous_cmd_ai 审计事件")
}

// TestGateAIAllowAndVeto AI 判安全 → 立即放行 → 否决窗口内加黑名单 → 终止回调触发 + 后续拦截。
func TestGateAIAllowAndVeto(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")

	vetoCh := make(chan struct{}, 1)
	verdict := h.gate.Review(context.Background(), h.metadata(), h.match(), func() {
		vetoCh <- struct{}{}
	})
	require.True(t, verdict.Allow, "AI 判安全应立即放行: %+v", verdict)

	// pending（否决窗口）应已注册。
	pending, err := h.gate.ListPending()
	require.NoError(t, err, "查询待确认列表失败: %v", err)
	require.False(t, len(pending) != 1, "放行后应存在 1 条否决窗口记录，实际 %d", len(pending))

	// AI-allow 窗口拒绝 allow 决定。
	if _, _, err := h.gate.Decide(pending[0].ID, "allow"); err == nil {
		t.Fatal("AI 判安全的窗口不应接受放行决定")
	}
	// 加黑名单：终止回调触发。
	if _, ok, err := h.gate.Decide(pending[0].ID, "block"); err != nil || !ok {
		t.Fatalf("否决失败: ok=%v err=%v", ok, err)
	}
	select {
	case <-vetoCh:
	case <-time.After(2 * time.Second):
		t.Fatal("否决后终止回调未触发")
	}
	// 同会话后续命中按黑名单拦截。
	again := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.False(t, again.Allow, "否决后同会话后续命令应拦截: %+v", again)
}

// TestGateAIFailureBlocks AI 渠道失败 → 直接拦截（保守默认）。
func TestGateAIFailureBlocks(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiUnavailable.Store(true)

	verdict := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.False(t, verdict.Allow, "AI 判断失败应拦截")
	require.True(t, strings.Contains(verdict.Reason, "AI 判断不可用"), "拒绝理由应说明 AI 不可用: %+v", verdict)
}

func TestGateMasterSwitchAndLargeReviewInput(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")
	match := h.match()
	match.Command = strings.Repeat("echo safe\n", 40000) + "rm -rf /"
	match.ExecutionContext = match.Command
	verdict := h.gate.Review(context.Background(), h.metadata(), match, nil)
	require.False(t, !verdict.Allow || h.aiCalls.Load() != 1, "大命令应进入完整 AI 审核，不能被本地输入阈值拒绝: %+v", verdict)
	settings := h.cfgManager.GetSettings()
	settings.ContentSafety.Enabled = false
	require.NoError(t, h.cfgManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	require.False(t, h.gate.Enabled(), "关闭总开关后，子规则与 AI 配置仍开启也不能启用审批")
}

func TestGateDisabled_WithoutConfigManager(t *testing.T) {
	gate := NewCmdGate(nil, nil, nil, nil)
	t.Cleanup(func() { require.NoError(t, gate.Close()) })
	require.False(t, gate.Enabled())
	require.Equal(t, config.DefaultAIGateWaitSeconds, gate.waitSeconds())
}

// TestGateDisabledWhenConfigOff 闸门关闭时 Enabled 为 false。
func TestGateDisabledWhenConfigOff(t *testing.T) {
	h := newGateTestHarness(t, 10)
	settings := h.cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.DangerousCmd.AIGate.Enabled = false
	require.NoError(t, h.cfgManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}), "关闭闸门失败")
	require.False(t, h.gate.Enabled(), "闸门关闭后 Enabled 应为 false")
}

// TestParseGateVerdict 确保格式错误、否定句和缺失理由不能被猜测为放行。
func TestParseGateVerdict(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		verdict   string
		wantError bool
	}{
		{name: "纯 JSON", raw: `{"verdict":"allow","reason":"无害"}`, verdict: "allow"},
		{name: "JSON 围栏", raw: "```json\r\n{\"verdict\":\"block\",\"reason\":\"删除根目录\"}\r\n```", verdict: "block"},
		{name: "带前后缀的 JSON", raw: "好的，我的判断是：\n{\"verdict\":\"block\",\"reason\":\"删除根目录\"}\n以上。", wantError: true},
		{name: "关键字不是裁决", raw: "BLOCK: 该命令危险", wantError: true},
		{name: "否定放行", raw: "I do not allow this command", wantError: true},
		{name: "缺失理由", raw: `{"verdict":"allow"}`, wantError: true},
		{name: "无效裁决", raw: `{"verdict":"unknown","reason":"allow or block"}`, wantError: true},
		{name: "无法解析", raw: "我不知道", wantError: true},
		{name: "空输出", raw: "   ", wantError: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			verdict, _, err := parseGateVerdict(testCase.raw)
			if testCase.wantError {
				require.Falsef(t, err == nil, "应返回解析错误: %q", testCase.raw)
				return
			}
			require.NoError(t, err, "解析失败: %v", err)
			require.False(t, verdict != testCase.verdict, "verdict = %q, want %q", verdict, testCase.verdict)
		})
	}
}

func TestGateOnlyReviewsRuleMatchesAcrossResponseModes(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		stream, tool bool
	}{
		{name: "非流式文本"},
		{name: "非流式工具参数", tool: true},
		{name: "流式文本", stream: true},
		{name: "流式工具参数", stream: true, tool: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			h := newGateTestHarness(t, 3)
			h.aiVerdict.Store("allow")
			pipeline := NewContentSafetyPipelineWithRecorder(h.cfgManager, h.recorder, h.gate)
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, pipeline, h.metadata())
			t.Cleanup(func() { ClearAttachedSensitiveData(c) })
			toolIndex := 0
			send := func(command string) {
				t.Helper()
				text := "```sh\n" + command + "\n```"
				if testCase.stream {
					var err error
					if testCase.tool {
						arguments, marshalErr := json.Marshal(map[string]string{"command": command})
						require.NoError(t, marshalErr)
						toolIndex++
						err = FeedAttachedStreamToolArgumentsForKey(c, fmt.Sprintf("tool-%d", toolIndex), string(arguments), "Bash")
					} else {
						payload, marshalErr := json.Marshal(map[string]any{
							"type":  "content_block_delta",
							"index": 0,
							"delta": map[string]string{"type": "text_delta", "text": text},
						})
						require.NoError(t, marshalErr)
						_, err = RestoreAttachedSSEEvent(c, "event: content_block_delta\ndata: "+string(payload)+"\n\n")
					}
					require.NoError(t, err)
					return
				}
				block := map[string]any{"type": "text", "text": text}
				if testCase.tool {
					block = map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]string{"command": command}}
				}
				body, err := json.Marshal(map[string]any{"content": []any{block}})
				require.NoError(t, err)
				hook := &contentSafetyPostResponseHook{cfgManager: h.cfgManager, recorder: h.recorder, gate: h.gate}
				if _, err := hook.Run(context.Background(), h.metadata(), HookResult{ResponseBody: body}); err != nil {
					t.Fatal(err)
				}
			}
			send("echo safe")
			require.False(t, h.aiCalls.Load() != 0 || len(h.recorder.entries) != 0, "未命中本地规则的命令不应调用 AI 或产生复核记录")
			send("rm -rf /\nsudo su")
			if !testCase.tool {
				send("LD_PRELOAD=/tmp/evil.so app")
				require.False(t, h.aiCalls.Load() != 0 || len(h.recorder.entries) != 0, "正文代码示例不应调用 AI 或产生命令复核记录")
				return
			}
			if h.aiCalls.Load() != 1 || len(h.recorder.entries) != 1 || !strings.Contains(h.recorder.entries[0].Command, "sudo su") {
				t.Fatalf("同一完整脚本的多条规则应一次审核全部内容: calls=%d records=%+v", h.aiCalls.Load(), h.recorder.entries)
			}
			send("LD_PRELOAD=/tmp/evil.so app")
			if h.aiCalls.Load() != 2 || len(h.recorder.entries) != 2 {
				t.Fatalf("第一段放行后仍须复核后续脚本: calls=%d records=%d", h.aiCalls.Load(), len(h.recorder.entries))
			}
			for _, entry := range h.recorder.entries {
				require.False(t, entry.ConversationID != h.metadata().ConversationID || entry.RequestID != h.metadata().RequestID ||
					entry.AIReview == nil || entry.AIReview.RequestID == "" || entry.AIReview.Model != "gate-model" ||
					entry.AIReview.ChannelName != "gate-ai" || entry.AIReview.Reason != "测试理由", "复核记录缺少会话关联或实际模型结论: %+v", entry)
			}
		})
	}
}

func TestGateDecisionReviewUsesConfiguredProtocolAndModel(t *testing.T) {
	for _, protocol := range []string{"chat", "decisions"} {
		t.Run(protocol, func(t *testing.T) {
			h := newGateTestHarness(t, 3)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.False(t, body["model"] != "approval-model", "审批模型没有覆盖渠道默认模型: %v", body["model"])
				w.Header().Set("Content-Type", "application/json")
				switch protocol {
				case "chat":
					_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{\"verdict\":\"allow\",\"reason\":\"命令目标明确\"}"}]}`))
				case "decisions":
					_, _ = w.Write([]byte(`{"answers":{"command_safety":{"type":"choice","choice":"allow"}}}`))
				}
			}))
			t.Cleanup(upstream.Close)
			channel := config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "approval-target", Name: "审批目标", BaseURL: upstream.URL, APIKeys: []string{"test-key"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "default-model"}}
			if protocol == "chat" {
				channel.ServiceType = "claude"
				if _, err := h.cfgManager.AddChannel("messages", channel); err != nil {
					t.Fatal(err)
				}
			} else {
				channel.ServiceType = "openai"
				if _, err := h.cfgManager.AddChannel("decisions", channel); err != nil {
					t.Fatal(err)
				}
			}
			settings := config.DangerousCmdAIGateConfig{Protocol: protocol, Model: "approval-model", ChannelID: channel.ID}
			review, err := h.gate.askModelWithAI(context.Background(), h.metadata(), h.match(), settings, h.cfgManager.GetGlobalAISettings())
			require.False(t, err != nil || review.Verdict != "allow" || review.Model != "approval-model" || review.ChannelName != channel.Name || review.Reason == "", "审批链路未使用配置目标或未解析决策答案: review=%+v err=%v", review, err)
			require.False(t, h.aiCalls.Load() != 0, "指定审批渠道不能调用原来的自动对话渠道")
		})
	}
}

func TestGateApprovalModelChangeInvalidatesReviewCache(t *testing.T) {
	h := newGateTestHarness(t, 3)
	h.aiVerdict.Store("allow")
	first, err := h.gate.reviewWithCache(context.Background(), h.metadata(), h.match())
	require.False(t, err != nil || first.Reused, "首次审核失败: %+v %v", first, err)
	second, err := h.gate.reviewWithCache(context.Background(), h.metadata(), h.match())
	require.False(t, err != nil || !second.Reused || h.aiCalls.Load() != 1, "相同审批配置应复用审核: %+v %v", second, err)
	settings := h.cfgManager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.DangerousCmd.AIGate.Model = "new-review-model"
	require.NoError(t, h.cfgManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	third, err := h.gate.reviewWithCache(context.Background(), h.metadata(), h.match())
	require.False(t, err != nil || third.Reused || third.Model != "new-review-model" || h.aiCalls.Load() != 2, "修改审批模型后必须重新送审: %+v %v", third, err)
}

func TestGatePromptHidesCredentials(t *testing.T) {
	match := sensitive.CommandMatch{
		ToolName: "Bash", Context: "tool",
		Command:          "rm -rf /; deploy --token=private-approval-token",
		ExecutionContext: `{"command":"rm -rf /; deploy --token=private-approval-token","cwd":"/workspace"}`,
	}
	identity := sensitive.CommandIdentity(match)
	prompt, err := buildGatePrompt(HookContext{APIType: "messages"}, match)
	require.NoError(t, err)
	require.False(t, len(prompt.Messages) != 1 || strings.Contains(prompt.Messages[0].Content, "private-approval-token") ||
		!strings.Contains(prompt.Messages[0].Content, "[凭据已隐藏]"), "审批提示词必须隐藏命令和参数中的凭据: %+v", prompt)
	other := match
	other.Command = strings.ReplaceAll(other.Command, "private-approval-token", "another-private-token")
	other.ExecutionContext = strings.ReplaceAll(other.ExecutionContext, "private-approval-token", "another-private-token")
	require.False(t, sensitive.CommandIdentity(other) == identity, "凭据不同的实际命令不能因为提示词脱敏而共用授权身份")
}

func TestGateFailureIsAuditedOnce(t *testing.T) {
	h := newGateTestHarness(t, 3)
	h.aiUnavailable.Store(true)
	pipeline := NewContentSafetyPipelineWithRecorder(h.cfgManager, h.recorder, h.gate)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, pipeline, h.metadata())
	t.Cleanup(func() { ClearAttachedSensitiveData(c) })
	err := FeedAttachedStreamToolArgumentsForKey(c, "tool-1", `{"command":"rm -rf /"}`, "Bash")
	safetyErr := ContentSafetyErrorFrom(err)
	require.False(t, safetyErr == nil || safetyErr.Code() != "DANGEROUS_COMMAND_BLOCKED", "AI 失败应明确拦截: %v", err)
	require.Falsef(t, len(h.recorder.entries) != 1 || h.recorder.entries[0].AIReview == nil || h.recorder.entries[0].AIReview.Verdict != "error", "一次 AI 失败应只产生一条完整审计记录: %+v", h.recorder.entries)
}

// TestGateStorePendingLifecycle 锁定 GateStore 的 pending 原子迁移。
func TestGateStorePendingLifecycle(t *testing.T) {
	store, err := sensitive.NewGateStore(filepath.Join(t.TempDir(), "gate.db"))
	require.NoError(t, err, "创建闸门存储失败: %v", err)
	t.Cleanup(func() { _ = store.Close() })

	pending, err := store.RecordPending(context.Background(), sensitive.GatePending{
		ConversationID: "conv-1", Rule: "destructive", Command: "rm -rf /",
		AIVerdict: "block", ExpiresAt: time.Now().Add(10 * time.Second),
	})
	require.NoError(t, err, "写入待确认记录失败: %v", err)
	waiting, err := store.ListWaiting(context.Background())
	require.False(t, err != nil || len(waiting) != 1, "应有 1 条等待记录: %v %d", err, len(waiting))
	// 同一条只能被迁移一次。
	if _, err := store.ResolvePending(context.Background(), pending.ID, "allowed"); err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	if _, err := store.ResolvePending(context.Background(), pending.ID, "blocked"); err != sensitive.ErrGatePendingNotFound {
		t.Fatalf("二次迁移应返回 ErrGatePendingNotFound，实际 %v", err)
	}
	// ExpireStalePending 只影响 waiting。
	if _, err := store.RecordPending(context.Background(), sensitive.GatePending{
		ConversationID: "conv-2", AIVerdict: "block", ExpiresAt: time.Now().Add(time.Second),
	}); err != nil {
		t.Fatalf("写入第二条待确认记录失败: %v", err)
	}
	affected, err := store.ExpireStalePending(context.Background())
	require.False(t, err != nil || affected != 1, "应清理 1 条 waiting 记录: %v %d", err, affected)
}

// TestGateStoreDecisions 锁定名单的"每会话每命令最新决定"语义。
func TestGateStoreDecisions(t *testing.T) {
	store, err := sensitive.NewGateStore(filepath.Join(t.TempDir(), "gate.db"))
	require.NoError(t, err, "创建闸门存储失败: %v", err)
	t.Cleanup(func() { _ = store.Close() })

	commandHash := sensitive.CommandIdentity(sensitive.CommandMatch{Command: "rm -rf /", Context: "tool"})
	otherHash := sensitive.CommandIdentity(sensitive.CommandMatch{Command: "rm -rf /tmp/build", Context: "tool"})
	if _, _, err := store.AddDecision(context.Background(), sensitive.GateDecision{ConversationID: "conv-1", Decision: "allow"}); err == nil {
		t.Fatal("缺少完整命令身份的授权必须显式拒绝")
	}
	if _, _, err := store.AddDecision(context.Background(), sensitive.GateDecision{ConversationID: "conv-1", CommandHash: commandHash, Decision: "allow"}); err != nil {
		t.Fatalf("写入白名单失败: %v", err)
	}
	decision, ok, err := store.LatestDecisionForCommand(context.Background(), "conv-1", commandHash)
	require.False(t, err != nil || !ok || decision.Decision != "allow", "应读到 allow: %v %v %+v", err, ok, decision)
	// 后决定覆盖先决定。
	if _, _, err := store.AddDecision(context.Background(), sensitive.GateDecision{ConversationID: "conv-1", CommandHash: commandHash, Decision: "block"}); err != nil {
		t.Fatalf("写入黑名单失败: %v", err)
	}
	decision, ok, err = store.LatestDecisionForCommand(context.Background(), "conv-1", commandHash)
	require.False(t, err != nil || !ok || decision.Decision != "block", "最新决定应为 block: %v %v %+v", err, ok, decision)
	if _, _, err := store.AddDecision(context.Background(), sensitive.GateDecision{ConversationID: "conv-1", CommandHash: otherHash, Decision: "allow"}); err != nil {
		t.Fatalf("写入另一命令的决定失败: %v", err)
	}
	// ListDecisions 同会话不同命令独立保留，同命令只保留最后决定。
	all, err := store.ListDecisions(context.Background())
	require.False(t, err != nil || len(all) != 2, "每命令应返回各自最新决定: %v %d", err, len(all))
	// 只解除一条命令，不能连带撤销其他命令。
	if _, err := store.RemoveDecisionsForConversation(context.Background(), "conv-1", commandHash); err != nil {
		t.Fatalf("解除名单失败: %v", err)
	}
	if _, ok, err := store.LatestDecisionForCommand(context.Background(), "conv-1", commandHash); err != nil || ok {
		t.Fatalf("解除后不应再有该命令决定: %v", err)
	}
	if decision, ok, err := store.LatestDecisionForCommand(context.Background(), "conv-1", otherHash); err != nil || !ok || decision.Decision != "allow" {
		t.Fatalf("其他命令的决定应保留: %v %v %+v", err, ok, decision)
	}
}

// TestGateAIReviewDedupPerCompleteCommand 只复用完整命令与执行上下文相同的 AI 结论。
func TestGateAIReviewDedupPerCompleteCommand(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")

	first := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.True(t, first.Allow, "AI 判安全应放行: %+v", first)
	if calls := h.aiCalls.Load(); calls != 1 {
		t.Fatalf("首次审查应恰好调用一次大模型，实际 %d 次", calls)
	}

	second := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.True(t, second.Allow, "相同命令应按 AI 结论放行: %+v", second)
	require.Falsef(t, first.AIReview == nil || second.AIReview == nil || first.AIReview.Reused ||
		!second.AIReview.Reused || first.AIReview.RequestID == "" || first.AIReview.RequestID != second.AIReview.RequestID, "复用记录应关联首次复核，且不修改首次记录: first=%+v second=%+v", first.AIReview, second.AIReview)
	if calls := h.aiCalls.Load(); calls != 1 {
		t.Fatalf("相同命令去重后不应再次调用大模型，实际 %d 次", calls)
	}
	pending, err := h.gate.ListPending()
	require.False(t, err != nil || len(pending) != 2, "复用 AI 放行仍应为本次调用建立否决窗口: %v %+v", err, pending)

	// 相同命令名但不同目标路径，不能复用前一次结论。
	differentPath := h.match()
	differentPath.Command = "rm -rf /home/user/build"
	differentPath.ExecutionContext = `{"command":"rm -rf /home/user/build","cwd":"/workspace"}`
	third := h.gate.Review(context.Background(), h.metadata(), differentPath, nil)
	require.True(t, third.Allow, "新命令经 AI 判安全应放行: %+v", third)
	if calls := h.aiCalls.Load(); calls != 2 {
		t.Fatalf("不同路径应重新送审，实际调用 %d 次", calls)
	}

	differentContext := h.match()
	differentContext.ExecutionContext = `{"command":"rm -rf /","cwd":"/other"}`
	fourth := h.gate.Review(context.Background(), h.metadata(), differentContext, nil)
	if !fourth.Allow || fourth.AIReview == nil || fourth.AIReview.Reused || h.aiCalls.Load() != 3 {
		t.Fatalf("工作目录变化应重新送审: calls=%d verdict=%+v", h.aiCalls.Load(), fourth)
	}

	// 不同会话、相同命令：去重不跨会话。
	otherMetadata := h.metadata()
	otherMetadata.ConversationID = "conv-dedup-other"
	fifth := h.gate.Review(context.Background(), otherMetadata, h.match(), nil)
	require.True(t, fifth.Allow, "不同会话 AI 判安全应放行: %+v", fifth)
	if calls := h.aiCalls.Load(); calls != 4 {
		t.Fatalf("不同会话应重新送审，实际调用 %d 次", calls)
	}
}

func TestGateReviewCacheInvalidationStaysWithinConversation(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")
	first := h.metadata()
	second := first
	second.ConversationID = "other-conversation"
	for _, metadata := range []HookContext{first, second} {
		if verdict := h.gate.Review(context.Background(), metadata, h.match(), nil); !verdict.Allow {
			t.Fatalf("初次审核应放行: %+v", verdict)
		}
	}
	h.gate.RemoveAIReview(first.ConversationID)
	verdict := h.gate.Review(context.Background(), second, h.match(), nil)
	if !verdict.Allow || verdict.AIReview == nil || !verdict.AIReview.Reused || h.aiCalls.Load() != 2 {
		t.Fatalf("解除一个会话不应使其他会话重新审核: calls=%d verdict=%+v", h.aiCalls.Load(), verdict)
	}
	verdict = h.gate.Review(context.Background(), first, h.match(), nil)
	if !verdict.Allow || verdict.AIReview == nil || verdict.AIReview.Reused || h.aiCalls.Load() != 3 {
		t.Fatalf("已解除会话必须重新审核: calls=%d verdict=%+v", h.aiCalls.Load(), verdict)
	}
}

func TestGateReviewInvalidationDoesNotReuseOldInflightCall(t *testing.T) {
	gate := NewCmdGate(nil, nil, nil, nil)
	first := gateReviewKey{conversationID: "first", command: "command"}
	second := gateReviewKey{conversationID: "second", command: "command"}
	oldFlight := &inflightGateReview{cacheable: true}
	otherFlight := &inflightGateReview{cacheable: true}
	gate.inflight[first] = oldFlight
	gate.inflight[second] = otherFlight
	gate.RemoveAIReview(first.conversationID)
	require.False(t, oldFlight.cacheable || gate.inflight[first] != nil, "失效前的审核不能重新写缓存，也不能供新请求复用")
	require.False(t, !otherFlight.cacheable || gate.inflight[second] != otherFlight, "其他会话的在途审核应继续正常缓存和复用")
}

func TestGateReviewCacheExpiresAndRemainsBounded(t *testing.T) {
	gate := NewCmdGate(nil, nil, nil, nil)
	expired := gateReviewKey{conversationID: "conversation", command: "expired"}
	gate.aiReviews[expired] = cachedGateReview{expiresAt: time.Now().Add(-time.Second)}
	if _, ok := gate.cachedAIReviewLocked(expired); ok {
		t.Fatal("过期的授权结论不能复用")
	}
	for index := 0; index <= maxAIReviewEntries; index++ {
		key := gateReviewKey{conversationID: "conversation", command: fmt.Sprint(index)}
		gate.cacheAIReviewLocked(key, sensitive.CommandAIReview{Verdict: "allow"})
	}
	require.False(t, len(gate.aiReviews) != maxAIReviewEntries, "缓存条数应受上限约束: %d", len(gate.aiReviews))
	latest := gateReviewKey{conversationID: "conversation", command: fmt.Sprint(maxAIReviewEntries)}
	if _, ok := gate.cachedAIReviewLocked(latest); !ok {
		t.Fatal("缓存满时仍应保留最新审核结论")
	}
}

// TestGateVetoWindowReleasesWaiter 锁定否决窗口结束后的资源清理：
// 请求取消后监听必须注销，不能继续占用等待名额或触发否决。
func TestGateVetoWindowReleasesWaiter(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")

	verdict := h.gate.Review(context.Background(), h.metadata(), h.match(), nil)
	require.True(t, verdict.Allow, "AI 判安全应放行: %+v", verdict)
	h.gate.mu.Lock()
	waiters := len(h.gate.waiters)
	h.gate.mu.Unlock()
	require.False(t, waiters != 0, "非流式放行不应创建后台否决监听")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verdict = h.gate.Review(ctx, h.metadata(), h.match(), func() { t.Error("请求取消不应触发人工否决") })
	require.True(t, verdict.Allow, "AI 缓存放行应成功建立流式否决窗口: %+v", verdict)
	h.gate.mu.Lock()
	waiters = len(h.gate.waiters)
	h.gate.mu.Unlock()
	require.False(t, waiters != 1, "应存在一个否决监听: waiters=%d", waiters)
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.gate.mu.Lock()
		waiters := len(h.gate.waiters)
		h.gate.mu.Unlock()
		if waiters == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("否决窗口结束后应归还等待名额")
}

func TestGateListDecisionNotifiesMatchingPendingOnly(t *testing.T) {
	h := newGateTestHarness(t, 10)
	metadata, match := h.metadata(), h.match()
	pending, decisionCh, err := h.gate.createPending(context.Background(), metadata, match, "block", "测试", true)
	require.NoError(t, err)
	defer h.gate.unregisterWaiter(pending.ID)
	other := match
	other.ExecutionContext = `{"command":"rm -rf /","cwd":"/different"}`
	otherPending, otherCh, err := h.gate.createPending(context.Background(), metadata, other, "block", "测试", true)
	require.NoError(t, err)
	defer h.gate.unregisterWaiter(otherPending.ID)
	if _, err := h.gate.AddDecision(metadata.ConversationID, "allow", match.Rule, match.Command, sensitive.CommandIdentity(match)); err != nil {
		t.Fatal(err)
	}
	select {
	case decision := <-decisionCh:
		require.False(t, decision != "allow", "决定 = %s", decision)
	default:
		t.Fatal("名单写入成功后必须通知正在等待的同一命令")
	}
	select {
	case <-otherCh:
		t.Fatal("不能放行执行上下文不同的命令")
	default:
	}
	current, err := h.store.GetPending(context.Background(), pending.ID)
	require.False(t, err != nil || current.Status != "allowed", "名单与 pending 状态必须同时提交: %+v, %v", current, err)
	late, err := h.store.RecordPending(context.Background(), sensitive.GatePending{
		ConversationID: metadata.ConversationID,
		CommandHash:    sensitive.CommandIdentity(match),
		ExpiresAt:      time.Now().Add(time.Minute),
	})
	require.False(t, err != nil || late.Status != "allowed", "在名单提交后才插入的 pending 必须读取实际决定: %+v, %v", late, err)
}

func TestGateListBlockVetoesActiveStream(t *testing.T) {
	h := newGateTestHarness(t, 10)
	h.aiVerdict.Store("allow")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vetoed := make(chan struct{}, 1)
	verdict := h.gate.Review(ctx, h.metadata(), h.match(), func() { vetoed <- struct{}{} })
	require.True(t, verdict.Allow, "AI 放行失败: %+v", verdict)
	match := h.match()
	if _, err := h.gate.AddDecision(h.metadata().ConversationID, "block", match.Rule, match.Command, sensitive.CommandIdentity(match)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-vetoed:
	case <-time.After(time.Second):
		t.Fatal("日志页加入黑名单后未否决正在输出的流")
	}
}

func TestSharedAIReviewCancellationIsScopedToWaiter(t *testing.T) {
	gate := NewCmdGate(nil, nil, nil, nil)
	shared, cancelShared := context.WithCancel(context.Background())
	defer cancelShared()
	flight := &inflightGateReview{done: make(chan struct{}), cancel: cancelShared, waiters: 2}
	key := gateReviewKey{conversationID: "conv-shared", command: "shared"}
	gate.inflight[key] = flight
	first, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	firstResult := make(chan error, 1)
	secondResult := make(chan GateVerdict, 1)
	go func() {
		_, err := gate.awaitAIReview(first, key, flight, false)
		firstResult <- err
	}()
	go func() {
		review, err := gate.awaitAIReview(context.Background(), key, flight, true)
		secondResult <- GateVerdict{Allow: err == nil && review.Verdict == "allow", AIReview: &review}
	}()
	cancelFirst()
	if err := <-firstResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("首个等待者应取消: %v", err)
	}
	require.False(t, shared.Err() != nil, "首个客户端取消不应中断其他等待者的模型调用")
	gate.aiReviewMu.Lock()
	flight.review = sensitive.CommandAIReview{Verdict: "allow"}
	close(flight.done)
	gate.aiReviewMu.Unlock()
	verdict := <-secondResult
	require.False(t, !verdict.Allow || !verdict.AIReview.Reused, "其余等待者应收到合并审核结果: %+v", verdict)
	require.True(t, errors.Is(shared.Err(), context.Canceled), "最后一个等待者退出后必须释放共享调用")
}
