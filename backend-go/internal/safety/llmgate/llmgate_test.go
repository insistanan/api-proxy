package llmgate

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/circuit"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

// newGateTestEnv 创建带临时配置文件与调度器的测试环境。
func newGateTestEnv(t *testing.T) (*config.ConfigManager, *scheduler.ChannelScheduler) {
	t.Helper()
	cfgManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() {
		assert.NoError(t, cfgManager.Close(), "关闭配置管理器失败")
	})
	// scheduler 的指标方法不允许 nil manager（ShouldSuspendKey 等直接调用其方法），
	// 各协议各建一份，决策审批也沿用真实调度和准入链路。
	metricsManagers := []*metrics.MetricsManager{
		metrics.NewMetricsManager(), metrics.NewMetricsManager(), metrics.NewMetricsManager(),
		metrics.NewMetricsManager(), metrics.NewMetricsManager(),
		metrics.NewMetricsManager(), metrics.NewMetricsManager(),
	}
	channelScheduler := scheduler.NewChannelScheduler(cfgManager, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages:   metricsManagers[0],
		scheduler.ChannelKindResponses:  metricsManagers[1],
		scheduler.ChannelKindGemini:     metricsManagers[2],
		scheduler.ChannelKindChat:       metricsManagers[3],
		scheduler.ChannelKindImages:     metricsManagers[4],
		scheduler.ChannelKindEmbeddings: metricsManagers[5],
		scheduler.ChannelKindDecisions:  metricsManagers[6],
	}, nil, urlhealth.NewURLManager(time.Minute, 1))
	t.Cleanup(channelScheduler.Stop)
	return cfgManager, channelScheduler
}

func TestCallDecisionProtocolsUseSelectedChannelAndModel(t *testing.T) {
	for _, protocol := range []string{"decisions", "systemone"} {
		t.Run(protocol, func(t *testing.T) {
			var received map[string]json.RawMessage
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.False(t, r.URL.Path != "/v1/decisions" || r.Header.Get("Authorization") != "Bearer decision-test-key", "决策请求路径或鉴权不正确: %s", r.URL.Path)
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&received))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"answers":{"command_safety":{"type":"choice","choice":"allow"}},"usage":{"input_tokens":18,"output_tokens":0}}`)
			}))
			t.Cleanup(upstream.Close)
			cfgManager, sch := newGateTestEnv(t)
			if _, err := cfgManager.AddChannel("decisions", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "decision-1", Name: "decision-reviewer", BaseURL: upstream.URL, ServiceType: "openai", APIKeys: []string{"decision-test-key"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "channel-default", ModelMapping: map[string][]string{"approval-alias": {"selected-decision-model"}}}}); err != nil {
				t.Fatal(err)
			}
			caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: sch}
			prompt := Prompt{
				Protocol: protocol, Model: "approval-alias", ModelMode: ModelMapped,
				Messages: []PromptMessage{{Role: "user", Content: `{"command":"rm -rf /tmp/build"}`}},
				Decision: &DecisionQuestion{Name: "command_safety", Instructions: "判断完整命令是否可以执行", Criteria: map[string]string{"allow": "安全", "block": "危险或无法确认"}},
			}
			result, err := caller.Call(context.Background(), "decision-1", prompt)
			require.NoError(t, err)
			require.False(t, result.Text != "allow" || result.Model != "selected-decision-model" || result.ChannelName != "decision-reviewer" || result.Usage == nil || result.Usage.InputTokens != 18, "决策审批结果或调用身份不正确: %+v", result)
			require.False(t, string(received["model"]) != `"selected-decision-model"` || received["messages"] != nil || received["max_tokens"] != nil, "决策请求不应被转为聊天请求，且应优先使用显式审批模型: %s", received)
			require.False(t, received["state"] == nil || received["input"] != nil || !strings.HasPrefix(string(received["questions"]), "{"), "Decisions 及旧配置别名应使用相同对象格式: %s", received)
			if _, err := caller.Call(context.Background(), "decision-1", Prompt{}); err == nil {
				t.Fatal("对话调用不能误用 Decisions 渠道")
			}
		})
	}
}

func TestDecisionResponseRejectsMissingOrInvalidAnswers(t *testing.T) {
	question := &DecisionQuestion{Name: "command_safety", Criteria: map[string]string{"allow": "安全", "block": "危险"}}
	for _, test := range []struct {
		protocol string
		body     string
	}{
		{"decisions", `{"answers":[]}`},
		{"decisions", `{"answers":{}}`},
		{"decisions", `{"answers":{"other":{"type":"choice","choice":"allow"}}}`},
		{"decisions", `{"answers":{"command_safety":{"type":"choice","choice":"unknown"}}}`},
		{"decisions", `{"answers":{"command_safety":{"type":"noul","noul":1}}}`},
		{"systemone", `{"answers":{"command_safety":{"type":"noul","noul":1}}}`},
		{"systemone", `{"answers":[{"name":"command_safety","type":"choice","choice":"allow"}]}`},
	} {
		if _, err := decodeDecisionResponse([]byte(test.body), Prompt{Protocol: test.protocol, Decision: question}); err == nil {
			t.Fatalf("缺失、重复或格式不符的决策答案不能放行: %s", test.body)
		}
	}
}

func TestReadBoundedResponse(t *testing.T) {
	t.Run("解码支持的编码", func(t *testing.T) {
		for _, encoding := range []string{"", "gzip", "deflate", "gzip-without-header"} {
			t.Run(encoding, func(t *testing.T) {
				plain := []byte(`{"content":[{"type":"text","text":"ok"}]}`)
				body := plain
				if encoding != "" {
					var compressed bytes.Buffer
					var writer io.WriteCloser
					if encoding == "deflate" {
						writer = zlib.NewWriter(&compressed)
					} else {
						writer = gzip.NewWriter(&compressed)
					}
					if _, err := writer.Write(plain); err != nil {
						t.Fatal(err)
					}
					require.NoError(t, writer.Close())
					body = compressed.Bytes()
				}
				response := &http.Response{Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
				if encoding != "gzip-without-header" {
					response.Header.Set("Content-Encoding", encoding)
				}
				decoded, err := readBoundedResponse(response)
				require.False(t, err != nil || !bytes.Equal(decoded, plain), "解码结果 = %s, %v", decoded, err)
			})
		}
	})
	t.Run("原始与解压后的响应体都有上限", func(t *testing.T) {
		large := bytes.Repeat([]byte("x"), maxResponseBodyBytes+1)
		if _, err := readBoundedResponse(&http.Response{Body: io.NopCloser(bytes.NewReader(large))}); err == nil {
			t.Fatal("原始响应体超过上限时必须报错")
		}
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write(large); err != nil {
			t.Fatal(err)
		}
		require.NoError(t, writer.Close())
		response := &http.Response{Body: io.NopCloser(bytes.NewReader(compressed.Bytes()))}
		if _, err := readBoundedResponse(response); !errors.Is(err, codec.ErrDecompressedBodyTooLarge) {
			t.Fatalf("小压缩体展开超过上限时必须保留错误类型: %v", err)
		}
	})
}

func TestGateNetworkErrorIsRetryableAndMasksActualKey(t *testing.T) {
	key := "q8!"
	cause := errors.New("request https://example.invalid/?key=" + key + ": connection closed")
	err := &gateAttemptError{Err: cause, message: redactCallText(cause.Error(), key)}
	require.False(t, strings.Contains(err.Error(), key), "即使实际 API Key 很短，错误文本也必须隐藏它")
	require.True(t, errors.Is(err, cause), "脱敏不能破坏原始错误链")
	require.True(t, isRetryable(err), "尚未收到 HTTP 状态码的网络错误应尝试下一 URL 或渠道")
	require.False(t, isRetryable(&gateAttemptError{StatusCode: http.StatusBadRequest}), "客户端参数错误不能当成网络故障重试")
}

func mustAddMessagesChannel(t *testing.T, cfgManager *config.ConfigManager, name, id string, active bool, keys []string) {
	t.Helper()
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: id, Name: name, BaseURL: "https://" + name + ".example.com", APIKeys: keys, ServiceType: "claude"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"}}); err != nil {
		t.Fatalf("添加 messages 渠道失败: %v", err)
	}
	if !active {
		cfg := cfgManager.GetConfig()
		for i := range cfg.Upstream {
			if cfg.Upstream[i].Name == name {
				cfg.Upstream[i].Status = "disabled"
				break
			}
		}
	}
}

// TestPickChannelPriorityOrder 锁定自动模式的四协议优先级：
// messages → responses → chat → gemini，先到先得。
func TestPickChannelPriorityOrder(t *testing.T) {
	cfgManager, sch := newGateTestEnv(t)
	// 只建 chat 与 gemini 渠道：messages/responses 为空应被跳过。
	if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "chat-primary", BaseURL: "https://chat.example.com", APIKeys: []string{"sk-chat"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "chat-model"}}); err != nil {
		t.Fatalf("添加 chat 渠道失败: %v", err)
	}
	if _, err := cfgManager.AddChannel("gemini", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "gemini-1", Name: "gemini-primary", BaseURL: "https://gemini.example.com", APIKeys: []string{"sk-gemini"}, ServiceType: "gemini"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "gemini-model"}}); err != nil {
		t.Fatalf("添加 gemini 渠道失败: %v", err)
	}
	selected, err := PickChannel(context.Background(), cfgManager, sch, "", "", nil)
	require.NoError(t, err, "PickChannel 失败: %v", err)
	require.Falsef(t, selected.Kind != scheduler.ChannelKindChat || selected.Upstream.Name != "chat-primary", "应优先选择 chat 渠道，实际: kind=%s name=%s", selected.Kind, selected.Upstream.Name)

	// 补一个 messages 渠道后应改选 messages。
	mustAddMessagesChannel(t, cfgManager, "messages-primary", "messages-1", true, []string{"sk-msg"})
	selected, err = PickChannel(context.Background(), cfgManager, sch, "", "", nil)
	require.NoError(t, err, "PickChannel 失败: %v", err)
	require.Falsef(t, selected.Kind != scheduler.ChannelKindMessages || selected.Upstream.Name != "messages-primary", "应优先选择 messages 渠道，实际: kind=%s name=%s", selected.Kind, selected.Upstream.Name)
}

// TestPickChannelSkipsUnusableChannels 锁定选渠只会落在可用且可解析出模型的渠道上。
func TestPickChannelSkipsUnusableChannels(t *testing.T) {
	t.Run("无 Key 与未启用的渠道被跳过", func(t *testing.T) {
		cfgManager, sch := newGateTestEnv(t)
		mustAddMessagesChannel(t, cfgManager, "no-key", "messages-1", true, nil)
		if _, err := cfgManager.AddChannel("responses", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "resp-1", Name: "disabled-resp", BaseURL: "https://resp.example.com", APIKeys: []string{"sk-resp"}, ServiceType: "openai"}}); err != nil {
			t.Fatalf("添加 responses 渠道失败: %v", err)
		}
		require.NoError(t, cfgManager.SetChannelStatusFor("responses", 0, config.ChannelStatusDisabled), "停用 responses 渠道失败")
		if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "chat-primary", BaseURL: "https://chat.example.com", APIKeys: []string{"sk-chat"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "chat-model"}}); err != nil {
			t.Fatalf("添加 chat 渠道失败: %v", err)
		}
		selected, err := PickChannel(context.Background(), cfgManager, sch, "", "", nil)
		require.NoError(t, err, "PickChannel 失败: %v", err)
		require.Falsef(t, selected.Kind != scheduler.ChannelKindChat, "无 Key 与未启用的渠道应被跳过，实际选到: kind=%s name=%s", selected.Kind, selected.Upstream.Name)
	})
	t.Run("解析不出模型的渠道在选渠阶段被排除", func(t *testing.T) {
		cfgManager, sch := newGateTestEnv(t)
		if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-1", Name: "no-default-model", BaseURL: "https://no-model.example.com", APIKeys: []string{"sk"}, ServiceType: "claude"}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1}}); err != nil {
			t.Fatalf("添加 messages 渠道失败: %v", err)
		}
		if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "chat-primary", BaseURL: "https://chat.example.com", APIKeys: []string{"sk-chat"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "chat-model"}}); err != nil {
			t.Fatalf("添加 chat 渠道失败: %v", err)
		}
		selected, err := PickChannel(context.Background(), cfgManager, sch, "", "", nil)
		require.NoError(t, err, "PickChannel 失败: %v", err)
		require.Falsef(t, selected.Kind != scheduler.ChannelKindChat || selected.Upstream.Name != "chat-primary", "应跳过解析不出模型的渠道，实际: kind=%s name=%s", selected.Kind, selected.Upstream.Name)
		if selected.Permit != nil {
			selected.Permit.Release()
		}
	})
	t.Run("仅配具体模型映射的渠道可解析模型并参与选渠", func(t *testing.T) {
		cfgManager, sch := newGateTestEnv(t)
		if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-map", Name: "mapping-only", BaseURL: "https://map.example.com", APIKeys: []string{"sk"}, ServiceType: "claude"}, UpstreamScheduling: config.UpstreamScheduling{Priority: 1}, UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{"claude-sonnet-4-5": {"upstream-sonnet"}}}}); err != nil {
			t.Fatalf("添加 messages 渠道失败: %v", err)
		}
		if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "chat-primary", BaseURL: "https://chat.example.com", APIKeys: []string{"sk-chat"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "chat-model"}}); err != nil {
			t.Fatalf("添加 chat 渠道失败: %v", err)
		}
		selected, err := PickChannel(context.Background(), cfgManager, sch, "", "", nil)
		require.NoError(t, err, "PickChannel 失败: %v", err)
		if selected.Permit != nil {
			selected.Permit.Release()
		}
		require.Falsef(t, selected.Kind != scheduler.ChannelKindMessages || selected.Upstream.Name != "mapping-only", "自动模式应优先命中仅配具体映射的 messages 渠道，实际: kind=%s name=%s", selected.Kind, selected.Upstream.Name)
	})
}

// TestPickChannelExplicitID 锁定显式指定行为：命中即用，不存在时显式报错（不静默回退）。
func TestPickChannelExplicitID(t *testing.T) {
	cfgManager, sch := newGateTestEnv(t)
	mustAddMessagesChannel(t, cfgManager, "messages-primary", "messages-1", true, []string{"sk-msg"})
	selected, err := PickChannel(context.Background(), cfgManager, sch, "messages-1", "", nil)
	require.NoError(t, err, "PickChannel 显式指定失败: %v", err)
	require.False(t, selected.Upstream.Name != "messages-primary", "应选中显式指定的渠道，实际: %s", selected.Upstream.Name)
	if _, err := PickChannel(context.Background(), cfgManager, sch, "not-exist", "", nil); err == nil {
		t.Fatal("指定不存在的渠道 ID 应返回错误")
	}
}

// TestPickChannelGroupRouting 锁定编排选渠：模型 ID（分组匹配词）命中分组内渠道，
// 空模型走兜底分组；编排产生的 in-flight 预留由 PreviewChannel 立即释放。
func TestPickChannelGroupRouting(t *testing.T) {
	cfgManager, sch := newGateTestEnv(t)
	pool, err := cfgManager.CreateChannelPool("messages", config.ChannelPool{Name: "glm 组", ModelMatcher: "glm"})
	require.NoError(t, err, "创建分组失败: %v", err)
	// 分组内渠道与兜底分组渠道各一，分组内渠道优先级更靠后也必须被模型路由选中。
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-glm", Name: "glm-channel", BaseURL: "https://glm.example.com", APIKeys: []string{"sk-glm"}, ServiceType: "claude", PoolID: pool.ID}, UpstreamScheduling: config.UpstreamScheduling{Priority: 9}}); err != nil {
		t.Fatalf("添加分组渠道失败: %v", err)
	}
	mustAddMessagesChannel(t, cfgManager, "fallback-channel", "messages-fallback", true, []string{"sk-fallback"})

	// releasePick 释放编排选渠占用的许可（直接调 PickChannel 的调用方职责）。
	releasePick := func(selected *SelectedChannel) {
		if selected.Permit != nil {
			selected.Permit.Release()
			selected.Permit = nil
		}
	}

	selected, err := PickChannel(context.Background(), cfgManager, sch, "", "glm", nil)
	require.NoError(t, err, "PickChannel 失败: %v", err)
	require.False(t, selected.Upstream.Name != "glm-channel", "模型 glm 应命中分组渠道，实际: %s", selected.Upstream.Name)
	releasePick(selected)

	selected, err = PickChannel(context.Background(), cfgManager, sch, "", "", nil)
	require.NoError(t, err, "PickChannel 失败: %v", err)
	require.False(t, selected.Upstream.Name != "fallback-channel", "空模型应走兜底分组，实际: %s", selected.Upstream.Name)
	releasePick(selected)

	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: sch}
	preview, err := caller.PreviewChannel(context.Background(), "", "glm")
	require.NoError(t, err, "PreviewChannel 失败: %v", err)
	require.False(t, preview.Upstream.Name != "glm-channel", "PreviewChannel 应命中分组渠道，实际: %s", preview.Upstream.Name)
	require.False(t, preview.Permit != nil, "PreviewChannel 不应保留许可（in-flight 预留 / 探测名额）")
	if inFlight := sch.GetChannelInFlight(scheduler.ChannelKindMessages, preview.ChannelIndex); inFlight != 0 {
		t.Fatalf("PreviewChannel 应释放 in-flight 预留，实际: %d", inFlight)
	}
}

// TestPreviewChannelReleasesCircuitProbe 锁定：PreviewChannel 占用的熔断半开探测名额必须释放。
func TestPreviewChannelReleasesCircuitProbe(t *testing.T) {
	cfgManager, sch := newGateTestEnv(t)
	mustAddMessagesChannel(t, cfgManager, "primary", "messages-1", true, []string{"sk-msg"})
	circuitManager := circuit.NewManager(circuit.Config{
		FailureThreshold: 1, MinRequests: 1, Cooldown: 20 * time.Millisecond, SuccessThreshold: 1,
	}, true)
	sch.SetCircuitManager(circuitManager)
	// 触发熔断 Open，等冷却到期（下次 Allow 惰性转 HalfOpen）。
	sch.RecordCircuitFailure(scheduler.ChannelKindMessages, 0)
	time.Sleep(30 * time.Millisecond)

	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: sch}
	preview, err := caller.PreviewChannel(context.Background(), "", "")
	require.NoError(t, err, "PreviewChannel 失败: %v", err)
	require.False(t, preview.Upstream.Name != "primary", "冷却到期的半开渠道应可被探测选中，实际: %s", preview.Upstream.Name)
	snap := circuitManager.SnapshotEntry("messages", 0)
	require.False(t, snap.State != circuit.StateHalfOpen, "渠道应处于半开状态，实际: %s", snap.State)
	require.False(t, snap.HalfOpenInFlight != 0, "PreviewChannel 必须释放熔断探测名额，实际 halfOpenInFlight=%d", snap.HalfOpenInFlight)
}

// TestCallFailoverAcrossChannels 锁定自动模式渠道级故障转移：
// 首选渠道整体失败后按四协议优先级换渠道，而不是整体报错。
func TestCallFailoverAcrossChannels(t *testing.T) {
	var brokenCount atomic.Int32
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		brokenCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream broken"}}`))
	}))
	t.Cleanup(broken.Close)
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl_ok","choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(working.Close)

	cfgManager, sch := newGateTestEnv(t)
	// messages 首选渠道始终 500；chat 渠道正常。
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-1", Name: "broken", BaseURL: broken.URL, APIKeys: []string{"sk-broken"}, ServiceType: "claude"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "m1"}}); err != nil {
		t.Fatalf("添加 messages 渠道失败: %v", err)
	}
	if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "working", BaseURL: working.URL, APIKeys: []string{"sk-working"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "m2"}}); err != nil {
		t.Fatalf("添加 chat 渠道失败: %v", err)
	}

	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: sch}
	result, err := caller.Call(context.Background(), "", Prompt{Messages: []PromptMessage{{Role: "user", Content: "ping"}}})
	require.NoError(t, err, "渠道级失败应换渠道重试，实际整体失败: %v", err)
	require.False(t, result.Text != "pong", "应取到 chat 渠道响应，实际: %q", result.Text)
	require.False(t, brokenCount.Load() == 0, "首选 messages 渠道应已被尝试过")
}

// TestCallClaudeUpstream 走完整 provider 链路：Claude serviceType 请求构造与响应文本抽取。
func TestCallClaudeUpstream(t *testing.T) {
	previousWriter, previousFlags := log.Writer(), log.Flags()
	previousGinWriter, previousGinErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	logStore, err := logger.Setup(&logger.Config{DBPath: filepath.Join(t.TempDir(), "logs.db")})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, logger.CloseDefault())
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
		gin.DefaultWriter, gin.DefaultErrorWriter = previousGinWriter, previousGinErrorWriter
	})
	var receivedBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(body, &receivedBody), "上游收到的请求体不是合法 JSON")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "msg_test",
			"role":    "assistant",
			"model":   "test-model",
			"content": []map[string]any{{"type": "text", "text": "{\"verdict\":\"allow\",\"reason\":\"测试命令无害\"}"}},
			"usage":   map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	t.Cleanup(upstream.Close)

	cfgManager, sch := newGateTestEnv(t)
	requestLogStore := metrics.NewRequestLogStore(logStore)
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-1", Name: "claude-primary", BaseURL: upstream.URL, APIKeys: []string{"sk-test"}, ServiceType: "claude"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"}}); err != nil {
		t.Fatalf("添加 messages 渠道失败: %v", err)
	}
	envCfg := config.DefaultEnvConfig()
	envCfg.EnableRequestLogs = true
	envCfg.EnableResponseLogs = true
	caller := &Caller{EnvConfig: envCfg, CfgManager: cfgManager, ChannelScheduler: sch, RequestLogStore: requestLogStore}
	result, err := caller.Call(context.Background(), "", Prompt{
		System:   "你是安全审查员",
		Messages: []PromptMessage{{Role: "user", Content: "命令: rm -rf /tmp/test"}},
		Metadata: CallMetadata{RequestID: "review-1", ParentRequestID: "request-1", ConversationID: "conversation-1", APIType: "cmd_gate"},
	})
	require.NoError(t, err, "Call 失败: %v", err)
	require.Falsef(t, !strings.Contains(result.Text, "allow"), "应抽取到响应文本，实际: %q", result.Text)
	require.False(t, result.Usage == nil || result.Usage.InputTokens != 10, "应返回上游 usage，实际: %+v", result.Usage)
	// system 可能被缓存断点注入改写为 blocks 数组，断言时取其文本。
	systemText := ""
	switch system := receivedBody["system"].(type) {
	case string:
		systemText = system
	case []any:
		for _, block := range system {
			if typed, ok := block.(map[string]any); ok {
				if text, _ := typed["text"].(string); text != "" {
					systemText = text
				}
			}
		}
	}
	if systemText != "你是安全审查员" {
		t.Fatalf("system 提示词未送达上游: %+v", receivedBody["system"])
	}
	require.False(t, receivedBody["model"] != "test-model", "应使用渠道 DefaultModel，实际: %v", receivedBody["model"])
	require.False(t, receivedBody["stream"] != false, "内部调用必须非流式: %v", receivedBody["stream"])
	require.False(t, result.RequestID != "review-1" || result.Model != "test-model" || result.ChannelName != "claude-primary", "应返回实际复核调用信息: %+v", result)
	require.NoError(t, logStore.Flush(), "刷新复核日志失败")
	// cmd_gate 类调用不写流量正文，避免复核刷屏；准入结果与请求元数据仍需记录。
	traffic, err := logStore.QueryTrafficByRequestID(context.Background(), "review-1")
	require.NoError(t, err, "读取复核准入日志失败: %v", err)
	for _, entry := range traffic {
		require.False(t, entry.Phase != logger.PhaseUpstreamAdmission, "cmd_gate 调用不应记录请求或响应正文: %+v", entry)
	}
	payloads, err := logStore.QueryRequestLogs(context.Background(), logger.QueryOptions{RequestID: "review-1"})
	require.False(t, err != nil || len(payloads) != 1, "网页请求日志应有内部调用记录: %d err=%v", len(payloads), err)
	var recorded metrics.RequestLogEntry
	require.NoError(t, json.Unmarshal(payloads[0], &recorded))
	require.False(t, recorded.ParentRequestID != "request-1" || recorded.ConversationID != "conversation-1" || recorded.APIType != "cmd_gate" || !recorded.Success, "复核日志应关联原请求与原会话: %+v", recorded)
	require.False(t, recorded.InputTokens != 10 || recorded.InputTotalTokens != 10, "请求日志应写入归一输入口径: %+v", recorded)
	require.NotNil(t, recorded.UpstreamSent)
	require.True(t, *recorded.UpstreamSent)
	require.Equal(t, http.StatusOK, recorded.UpstreamStatusCode)
	// 渠道日志与请求日志共用 tokenusage.AttemptNumbers，界面展示的也是同一份总量。
	channelLogs := sch.GetChannelLogStore(scheduler.ChannelKindMessages).Get(0)
	require.False(t, len(channelLogs) != 1 || channelLogs[0].InputTokens != 10 || channelLogs[0].InputTotalTokens != 10, "渠道日志应写入归一输入口径: %+v", channelLogs)
	// 非 cmd_gate 的内部调用开启正文日志时记录提交内容、上游请求和响应。
	if _, err := caller.Call(context.Background(), "", Prompt{
		Messages: []PromptMessage{{Role: "user", Content: "assistant ping"}},
		Metadata: CallMetadata{RequestID: "review-body", ParentRequestID: "request-2"},
	}); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, logStore.Flush(), "刷新助手日志失败")
	traffic, err = logStore.QueryTrafficByRequestID(context.Background(), "review-body")
	require.NoError(t, err, "读取助手正文日志失败: %v", err)
	bodyTraffic := make(map[string]logger.TrafficLog)
	for _, entry := range traffic {
		require.False(t, entry.APIType == "cmd_gate" || strings.Contains(entry.HeadersJSON, "sk-test"), "调用分类应正确且请求头密钥必须脱敏: %+v", entry)
		if entry.Phase == logger.PhaseUpstreamAdmission {
			continue
		}
		if _, duplicate := bodyTraffic[entry.Phase]; duplicate {
			t.Fatalf("同一调用的正文阶段不应重复记录: %+v", entry)
		}
		bodyTraffic[entry.Phase] = entry
	}
	require.False(t, len(bodyTraffic) != 3 || bodyTraffic[logger.PhaseClientRequest].Body == "" || bodyTraffic[logger.PhaseUpstreamRequest].Body == "" || bodyTraffic[logger.PhaseUpstreamResponse].Body == "", "非 cmd_gate 调用应持久化提交内容、上游请求和响应: %+v", traffic)
	envCfg.EnableRequestLogs = false
	envCfg.EnableResponseLogs = false
	if _, err := caller.Call(context.Background(), "", Prompt{
		Messages: []PromptMessage{{Role: "user", Content: "不记录正文"}},
		Metadata: CallMetadata{RequestID: "review-no-body"},
	}); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, logStore.Flush(), "刷新关闭正文后的日志失败")
	traffic, err = logStore.QueryTrafficByRequestID(context.Background(), "review-no-body")
	require.NoError(t, err, "读取关闭正文后的日志失败: %v", err)
	for _, entry := range traffic {
		require.False(t, entry.Phase != logger.PhaseUpstreamAdmission, "关闭正文日志后不应继续记录请求或响应正文: %+v", entry)
	}
	payloads, err = logStore.QueryRequestLogs(context.Background(), logger.QueryOptions{RequestID: "review-no-body"})
	require.False(t, err != nil || len(payloads) != 1, "关闭正文日志不应丢失请求元数据: %d err=%v", len(payloads), err)
}

func TestCall_HTTPRejectionSeparatesKeyRetryFromModelFallback(t *testing.T) {
	for _, tc := range []struct {
		name, body, reason                string
		status                            int
		retryKey, retryModel, unavailable bool
	}{
		{"审核错误码否决两种重试", `{"error":{"code":"content_policy_violation"}}`, "content_policy", 500, false, false, false},
		{"仅类型拒绝不扩大换 Key 否决", `{"error":{"type":"invalid_request_error"}}`, "invalid_request_error", 500, true, false, false},
		{"模型不存在允许换模型", `{"error":{"code":"model_not_found","param":"model"}}`, "model_unavailable", 404, false, true, true},
		{"普通 404 不推断模型不存在", `{"error":{"message":"not found"}}`, "upstream_not_found", 404, false, false, false},
		{"凭据错误允许换模型", `{"error":{"code":"invalid_api_key"}}`, "auth", 400, false, true, false},
		{"嵌套拒绝仅参与观测", `{"response":{"error":{"error":{"code":"content_filter"}}}}`, "content_policy", 502, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			cfg, sch := newGateTestEnv(t)
			channel, err := cfg.AddChannel("messages", config.UpstreamConfig{
				UpstreamIdentity:     config.UpstreamIdentity{Name: "test", BaseURL: server.URL, APIKeys: []string{"test-key"}, ServiceType: "claude"},
				UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"},
			})
			require.NoError(t, err)
			caller := Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfg, ChannelScheduler: sch}
			_, err = caller.Call(t.Context(), channel.ID, Prompt{Messages: []PromptMessage{{Role: "user", Content: "ping"}}})
			var attempt *gateAttemptError
			require.ErrorAs(t, err, &attempt)
			require.Equal(t, tc.status, attempt.StatusCode)
			require.Equal(t, tc.retryKey, isRetryable(err))
			require.Equal(t, tc.retryModel, canRetryGlobal(err))
			require.Equal(t, tc.unavailable, IsModelUnavailable(err))
			logs := sch.GetChannelLogStore(scheduler.ChannelKindMessages).Get(channel.Index)
			require.Len(t, logs, 1)
			require.Equal(t, tc.reason, logs[0].ErrorType)
		})
	}
}

func TestCall_DistinguishesRejectionFromBrokenStream(t *testing.T) {
	const quota = `{"type":"error","error":{"code":"insufficient_quota"}}`
	for _, tc := range []struct {
		name, contentType, body, reason string
		endpointFailure                 bool
	}{
		{"错误信封", "application/json", quota, "quota", false},
		{"流内拒绝", "text/event-stream", "data: " + quota + "\n\n", "quota", false},
		{"缺少终态", "text/event-stream", "data: {\"type\":\"message_start\",\"message\":{}}\n\n", "stream_incomplete", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			cfg, sch := newGateTestEnv(t)
			_, err := cfg.AddChannel("messages", config.UpstreamConfig{
				UpstreamIdentity:     config.UpstreamIdentity{ID: "gate", Name: "test", BaseURL: server.URL, APIKeys: []string{"test-key"}, ServiceType: "claude"},
				UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"},
			})
			require.NoError(t, err)
			caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfg, ChannelScheduler: sch}
			_, err = caller.Call(t.Context(), "gate", Prompt{Messages: []PromptMessage{{Role: "user", Content: "ping"}}})
			require.Error(t, err)
			attempts := sch.GetChannelLogStore(scheduler.ChannelKindMessages).Get(0)
			require.Len(t, attempts, 1)
			require.Equal(t, tc.reason, attempts[0].ErrorType)
			require.Equal(t, http.StatusOK, attempts[0].StatusCode)
			urls := sch.GetSortedURLsForChannel(scheduler.ChannelKindMessages, 0, []string{server.URL, "https://backup.example"})
			require.Equal(t, tc.endpointFailure, urls[0].URL != server.URL)
		})
	}
}

// TestCallTimeout 锁定整体超时生效：超时必须作为错误返回，由闸门按失败即拦截处理。
func TestCallTimeout(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		upstream.Close()
	})

	cfgManager, sch := newGateTestEnv(t)
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-1", Name: "slow", BaseURL: upstream.URL, APIKeys: []string{"sk-test"}, ServiceType: "claude"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"}}); err != nil {
		t.Fatalf("添加渠道失败: %v", err)
	}
	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: cfgManager, ChannelScheduler: sch, TimeoutSecs: 1}
	if _, err := caller.Call(context.Background(), "", Prompt{Messages: []PromptMessage{{Role: "user", Content: "ping"}}}); err == nil {
		t.Fatal("上游超时应返回错误")
	}
	attempts := sch.GetChannelLogStore(scheduler.ChannelKindMessages).Get(0)
	require.Len(t, attempts, 1)
	require.Equal(t, "failed", attempts[0].Status)
	require.Equal(t, "request_timeout", attempts[0].ErrorType)
}

// TestPickChannelAutoScansNamedPools 锁定：空模型的自动选渠必须扫描命名分组内的渠道，
// 不能只看兜底分组，否则 messages 渠道全在命名分组时会降级到 chat。
func TestPickChannelAutoScansNamedPools(t *testing.T) {
	cfgManager, sch := newGateTestEnv(t)
	pool, err := cfgManager.CreateChannelPool("messages", config.ChannelPool{Name: "命名分组", ModelMatcher: "foo"})
	require.NoError(t, err, "创建分组失败: %v", err)
	// messages 渠道全部挂在命名分组（兜底分组为空），且配置了默认模型。
	if _, err := cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "messages-named", Name: "named-channel", BaseURL: "https://named.example.com", APIKeys: []string{"sk-named"}, ServiceType: "claude", PoolID: pool.ID}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "named-model"}}); err != nil {
		t.Fatalf("添加命名分组渠道失败: %v", err)
	}
	if _, err := cfgManager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "chat-1", Name: "chat-fallback", BaseURL: "https://chat.example.com", APIKeys: []string{"sk-chat"}, ServiceType: "openai"}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "chat-model"}}); err != nil {
		t.Fatalf("添加 chat 渠道失败: %v", err)
	}

	selected, err := PickChannel(context.Background(), cfgManager, sch, "", "", nil)
	require.NoError(t, err, "PickChannel 失败: %v", err)
	require.Falsef(t, selected.Kind != scheduler.ChannelKindMessages || selected.Upstream.Name != "named-channel", "自动模式应全池扫描选中 messages 命名分组渠道，实际: kind=%s name=%s", selected.Kind, selected.Upstream.Name)
	if selected.Permit != nil {
		selected.Permit.Release()
		selected.Permit = nil
	}
}
