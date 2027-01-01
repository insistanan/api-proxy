// R2-a 验收测试：单渠道尝试的每个出口必须携带显式渠道健康结果
// （成功 / 真实失败 / 中性），与 Handled（响应是否写回）、FailoverError
// （重试决定）三件事分开表达。对应方案 5.1 表。
package proxycore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/circuit"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/metrics"
)

// healthAttemptEnv 装配 UpstreamAttempt 所需的最小环境。
type healthAttemptEnv struct {
	t                *testing.T
	cfgManager       *config.ConfigManager
	metricsManager   *metrics.MetricsManager
	channelScheduler *scheduler.ChannelScheduler
}

func TestAttemptPreflight_MissingDependenciesStopBeforeSelection(t *testing.T) {
	env := newHealthAttemptEnv(t)
	base := newHealthAttempt(env, "https://unused.example", []string{"key-a"})
	for name, remove := range map[string]func(*UpstreamAttempt){
		"Context.Request":  func(a *UpstreamAttempt) { a.Context = nil },
		"Upstream":         func(a *UpstreamAttempt) { a.Upstream = nil },
		"ConfigManager":    func(a *UpstreamAttempt) { a.ConfigManager = nil },
		"ChannelScheduler": func(a *UpstreamAttempt) { a.ChannelScheduler = nil },
		"EnvConfig":        func(a *UpstreamAttempt) { a.EnvConfig = nil },
		"MetricsManager":   func(a *UpstreamAttempt) { a.MetricsManager = nil },
		"NextAPIKey":       func(a *UpstreamAttempt) { a.NextAPIKey = nil },
		"BuildRequest":     func(a *UpstreamAttempt) { a.BuildRequest = nil },
		"HandleSuccess":    func(a *UpstreamAttempt) { a.HandleSuccess = nil },
	} {
		t.Run(name, func(t *testing.T) {
			a := base
			remove(&a)
			result := a.TryWithModelMappingFailover()
			require.ErrorContains(t, result.LastError, name)
			require.False(t, result.Handled || result.Attempted)
			require.True(t, result.AbortFailover)
			require.Equal(t, channelHealthNeutral, result.Health)
		})
	}
	base.URLResults = nil
	base.AllowModelFailover = true
	base.Upstream.ModelMapping = map[string][]string{"*": {"first", "second"}}
	result := base.TryWithModelMappingFailover()
	require.ErrorContains(t, result.LastError, "URL")
	require.False(t, result.Handled || result.Attempted || result.AbortFailover)
	require.Equal(t, channelHealthNeutral, result.Health)
}

func TestUnsupportedProtocolSkipsKeysURLsAndLocalModels(t *testing.T) {
	env := newHealthAttemptEnv(t)
	attempt := newHealthAttempt(env, "https://unused.example", []string{"key-a", "key-b"})
	attempt.AllowModelFailover = true
	attempt.Upstream.ModelMapping = map[string][]string{"test-model": {"first", "second"}}
	attempt.URLResults = BuildDefaultURLResults([]string{"https://unused.example", "https://other.example"})
	builds := 0
	urlFailures := 0
	attempt.MarkURLFailure = func(string) { urlFailures++ }
	attempt.BuildRequest = func(*ProxyContext, *config.UpstreamConfig, string) (*http.Request, error) {
		builds++
		return nil, fmt.Errorf("转换失败: %w", &types.UnsupportedProtocolError{Err: errors.New("只能使用原生 Responses")})
	}
	result := attempt.TryWithModelMappingFailover()
	require.False(t, result.Handled || result.Health != channelHealthNeutral || !types.IsUnsupportedProtocol(result.LastError), "协议不支持应保留错误并中性交给其他渠道: %+v", result)
	require.False(t, builds != 1 || urlFailures != 0, "不应更换 Key/URL/同协议模型: builds=%d, urlFailures=%d", builds, urlFailures)
	for _, key := range attempt.Upstream.APIKeys {
		if got := env.metricsManager.GetKeyMetrics(attempt.Upstream.BaseURL, key, 0); got != nil && got.FailureCount != 0 {
			t.Fatalf("本地协议错误不能计入 Key 健康: %+v", got)
		}
	}
}

func TestFailoverFailureKeepsRealErrorInEitherOrder(t *testing.T) {
	unsupported := &types.UnsupportedProtocolError{Err: errors.New("候选协议无法执行内置搜索")}
	protocolFailure := &FailoverError{Status: http.StatusBadRequest, Body: []byte(`{"error":"不支持协议"}`)}
	realFailure := &FailoverError{Status: http.StatusBadGateway, Body: []byte(`{"error":"上游连接失败"}`)}
	for _, realFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("真实失败优先出现=%v", realFirst), func(t *testing.T) {
			var aggregated *FailoverError
			var lastErr error
			if realFirst {
				aggregated, lastErr = mergeFailoverFailure(aggregated, lastErr, realFailure, nil)
				aggregated, lastErr = mergeFailoverFailure(aggregated, lastErr, protocolFailure, unsupported)
			} else {
				aggregated, lastErr = mergeFailoverFailure(aggregated, lastErr, protocolFailure, unsupported)
				aggregated, lastErr = mergeFailoverFailure(aggregated, lastErr, realFailure, nil)
			}
			require.False(t, aggregated != realFailure || types.IsUnsupportedProtocol(lastErr), "不能用本地协议错误覆盖真实上游失败: failure=%+v error=%v", aggregated, lastErr)
		})
	}
	for _, fuzzy := range []bool{false, true} {
		c := newAttemptTestContext(context.Background())
		HandleAllChannelsFailed(c, fuzzy, protocolFailure, unsupported, "Responses")
		if c.Writer.Status() != http.StatusBadRequest {
			t.Fatalf("全协议不支持必须清晰400，fuzzy=%v status=%d", fuzzy, c.Writer.Status())
		}
	}
}

type testLocalResponseError struct{ error }

func (testLocalResponseError) LocalResponseError() bool { return true }

func TestLocalResponseCommitFailureIsNeutralAndStopsRetry(t *testing.T) {
	env := newHealthAttemptEnv(t)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	attempt := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"})
	attempt.HandleSuccess = func(*ProxyContext, *http.Response, *config.UpstreamConfig, string) (*types.Usage, error) {
		return nil, testLocalResponseError{error: errors.New("本地压缩窗口提交失败")}
	}
	result := attempt.TryWithModelMappingFailover()
	if !result.Handled || result.SuccessKey != "" || result.Health != channelHealthNeutral || attempt.Context.Writer.Status() != http.StatusInternalServerError {
		t.Fatalf("本地提交失败必须500中性终止: result=%+v status=%d", result, attempt.Context.Writer.Status())
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("上游成功后的本地提交失败不能重发，实际发送%d次", got)
	}
	for _, key := range attempt.Upstream.APIKeys {
		if got := env.metricsManager.GetKeyMetrics(server.URL, key, 0); got != nil && got.FailureCount != 0 {
			t.Fatalf("成功上游不能因本地提交失败记故障: %+v", got)
		}
	}
}

func TestClientSetupFailure_NeutralWithoutKeyRotation(t *testing.T) {
	env := newHealthAttemptEnv(t)
	attempt := newHealthAttempt(env, "https://unused.example", []string{"key-a", "key-b"})
	attempt.IsStream = true
	attempt.EnvConfig.ResponseHeaderTimeout = -1
	builds := 0
	build := attempt.BuildRequest
	attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		return build(c, up, key)
	}
	attempt.MarkURLFailure = func(string) { t.Fatal("客户端未创建，不应标记地址失败") }
	result := attempt.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, httpclient.ErrClientSetup)
	require.True(t, result.Attempted)
	require.False(t, result.Handled)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.Equal(t, 1, builds)
}

func TestCompatibilityRetry_ClientSetupFailureStopsWithoutKeyPenalty(t *testing.T) {
	env := newHealthAttemptEnv(t)
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"unsupported parameter","param":"prompt_cache_key"}}`)
	}))
	defer server.Close()
	a := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"})
	a.RequestBody = []byte("{}")
	build := a.BuildRequest
	builds := 0
	a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		require.Equal(t, "key-a", key)
		if up.DisablePromptCacheKey {
			a.EnvConfig.ResponseHeaderTimeout = -1
		}
		return build(c, up, key)
	}
	a.MarkURLFailure = func(string) { t.Fatal("客户端创建失败不能标记地址故障") }
	result := a.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, httpclient.ErrClientSetup)
	require.True(t, result.Attempted)
	require.False(t, result.Handled)
	require.Nil(t, result.FailoverError)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.Equal(t, 2, builds)
	require.Equal(t, int32(1), sent.Load())
	require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
	if m := env.metricsManager.GetKeyMetrics(server.URL, "key-a", 0); m != nil {
		require.Zero(t, m.FailureCount)
	}
}

func TestRequestLogReadFailure_NeutralAndClosesBody(t *testing.T) {
	env := newHealthAttemptEnv(t)
	a := newHealthAttempt(env, "https://unused.example", []string{"key-a", "key-b"})
	a.EnvConfig.EnableRequestLogs = true
	body := &countedResponseBody{Reader: strings.NewReader("{}")}
	builds := 0
	a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, up.BaseURL, body)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "text/plain")
		req.GetBody = func() (io.ReadCloser, error) { return nil, io.ErrUnexpectedEOF }
		return req, nil
	}
	a.MarkURLFailure = func(string) { t.Fatal("日志读取失败不能标记地址故障") }
	result := a.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, errRequestLog)
	require.ErrorIs(t, result.LastError, io.ErrUnexpectedEOF)
	require.False(t, isTransportError(result.LastError))
	require.True(t, body.closed)
	require.True(t, result.Attempted)
	require.False(t, result.Handled)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.Equal(t, 1, builds)
}

func TestMappedTarget_CancelDuringKeySelectionPreservesSourceResult(t *testing.T) {
	for _, sourceFailed := range []bool{false, true} {
		t.Run(fmt.Sprintf("sourceFailed=%t", sourceFailed), func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			server := newRecordingServer(t, func(int, *http.Request, string) (int, string) {
				return http.StatusBadGateway, `{"error":{"message":"bad gateway"}}`
			})
			a := newHealthAttempt(env, server.server.URL, []string{"local-key"})
			target, err := env.cfgManager.AddChannel("messages", config.UpstreamConfig{
				UpstreamIdentity: config.UpstreamIdentity{ID: "target", Name: "target", BaseURL: server.server.URL, APIKeys: []string{"target-key"}},
			})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.Context = newAttemptTestContext(ctx)
			a.AllowModelFailover = true
			a.Upstream.ModelMapping = map[string][]string{"*": {"remote", "unused"}}
			a.Upstream.ModelMappingChannels = map[string]map[string]string{"*": {"remote": "target"}}
			wantHealth, wantSends := channelHealthNeutral, 0
			if sourceFailed {
				a.Upstream.ModelMapping["*"] = []string{"local", "remote", "unused"}
				wantHealth, wantSends = channelHealthFailure, 1
			}
			selectKey := a.NextAPIKey
			a.NextAPIKey = func(up *config.UpstreamConfig, failed map[string]bool) (string, error) {
				if up.ID == "target" {
					cancel()
				}
				return selectKey(up, failed)
			}
			result := a.TryWithModelMappingFailover()
			require.ErrorIs(t, result.LastError, context.Canceled)
			require.True(t, result.Handled)
			require.Equal(t, sourceFailed, result.Attempted)
			require.Equal(t, wantHealth, result.Health)
			require.Equal(t, wantSends, server.requestCount())
			require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, target.Index))
		})
	}
}

func TestMappedHalfOpen_NoKeyReleasesProbe(t *testing.T) {
	env := newHealthAttemptEnv(t)
	a := newHealthAttempt(env, "https://source.example", []string{"source-key"})
	target, err := env.cfgManager.AddChannel("messages", config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{ID: "target", Name: "target", BaseURL: "https://target.example", APIKeys: []string{"target-key"}},
	})
	require.NoError(t, err)
	a.Upstream.ModelMapping = map[string][]string{"*": {"remote"}}
	a.Upstream.ModelMappingChannels = map[string]map[string]string{"*": {"remote": "target"}}
	synctest.Test(t, func(t *testing.T) {
		manager := circuit.NewManager(circuit.Config{FailureThreshold: 1, MinRequests: 1, Cooldown: time.Minute, SuccessThreshold: 1}, true)
		env.channelScheduler.SetCircuitManager(manager)
		manager.RecordFailure("messages", target.Index)
		time.Sleep(time.Minute)
		noKey := errors.New("没有可用密钥")
		a.NextAPIKey = func(up *config.UpstreamConfig, _ map[string]bool) (string, error) {
			require.Equal(t, "target", up.ID)
			require.Equal(t, 1, manager.SnapshotEntry("messages", target.Index).HalfOpenInFlight)
			return "", noKey
		}
		result := a.TryWithModelMappingFailover()
		require.ErrorIs(t, result.LastError, noKey)
		require.False(t, result.Attempted || result.Handled)
		require.Equal(t, channelHealthNeutral, result.Health)
		state := manager.SnapshotEntry("messages", target.Index)
		require.Equal(t, circuit.StateHalfOpen, state.State)
		require.Zero(t, state.HalfOpenInFlight)
		require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, target.Index))
	})
}

func TestUnavailableMapping_NoCandidateAttempted(t *testing.T) {
	for _, fuzzy := range []bool{false, true} {
		t.Run(fmt.Sprintf("fuzzy=%t", fuzzy), func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			a := newHealthAttempt(env, "https://unused.example", []string{"local-key"})
			a.AllowModelFailover = fuzzy
			a.Upstream.ModelMapping = map[string][]string{"*": {"remote"}}
			a.Upstream.ModelMappingChannels = map[string]map[string]string{"*": {"remote": "missing-channel"}}
			a.NextAPIKey = func(*config.UpstreamConfig, map[string]bool) (string, error) {
				t.Fatal("目标不可用时不应选择源渠道密钥")
				return "", nil
			}
			result := a.TryWithModelMappingFailover()
			require.ErrorContains(t, result.LastError, "missing-channel")
			require.False(t, result.Handled || result.Attempted)
			require.Equal(t, !fuzzy, result.AbortFailover)
			require.Equal(t, channelHealthNeutral, result.Health)
		})
	}
}

func TestMappingFailure_OnlySourceFailuresAffectSourceHealth(t *testing.T) {
	for _, withLocal := range []bool{false, true} {
		t.Run(fmt.Sprintf("local=%t", withLocal), func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			var sent atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"bad gateway"}}`)
			}))
			defer server.Close()
			a := newHealthAttempt(env, server.URL, []string{"local-key"})
			target, err := env.cfgManager.AddChannel("messages", config.UpstreamConfig{
				UpstreamIdentity:     config.UpstreamIdentity{ID: "target", Name: "target", BaseURL: server.URL, APIKeys: []string{"target-key"}},
				UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"own-model"}}},
			})
			require.NoError(t, err)
			a.RequestedModel = ""
			a.AllowModelFailover = true
			a.Upstream.ModelMapping = map[string][]string{"*": {"remote"}}
			a.Upstream.ModelMappingChannels = map[string]map[string]string{"*": {"remote": "target"}}
			wantHealth, wantCalls := channelHealthNeutral, int32(1)
			if withLocal {
				a.Upstream.ModelMapping["*"] = []string{"local", "remote"}
				wantHealth, wantCalls = channelHealthFailure, 2
			}
			build := a.BuildRequest
			a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
				want := map[string]string{"local-key": "local", "target-key": "remote"}
				require.Equal(t, want[key], config.ResolveUpstreamModel("", up))
				return build(c, up, key)
			}
			result := a.TryWithModelMappingFailover()
			require.False(t, result.Handled)
			require.True(t, result.Attempted)
			require.Equal(t, wantHealth, result.Health)
			require.Equal(t, wantCalls, sent.Load())
			require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, target.Index))
			stored, found := env.cfgManager.FindChannelByID("target")
			require.True(t, found)
			require.Equal(t, "own-model", config.ResolveUpstreamModel("", &stored.Upstream))
		})
	}
}

func TestUnsupportedProtocolContinuesMappedTargets(t *testing.T) {
	for _, mappedFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("先映射不支持渠道=%v", mappedFirst), func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"ok":true}`)
			}))
			defer server.Close()
			attempt := newHealthAttempt(env, "https://unused.example", []string{"source-key"})
			for _, up := range []config.UpstreamConfig{
				{UpstreamIdentity: config.UpstreamIdentity{ID: "unsupported", Name: "不支持目标", BaseURL: "https://unsupported.example", APIKeys: []string{"bad-key"}}},
				{UpstreamIdentity: config.UpstreamIdentity{ID: "native", Name: "原生目标", BaseURL: server.URL, APIKeys: []string{"native-key"}, ServiceType: "responses"}},
			} {
				if _, err := env.cfgManager.AddChannel("messages", up); err != nil {
					t.Fatal(err)
				}
			}
			require.NoError(t, env.cfgManager.SetFuzzyModeEnabled(true))
			attempt.AllowModelFailover = true
			attempt.Upstream.ModelMapping = map[string][]string{"test-model": {"bad-model", "native-model"}}
			attempt.Upstream.ModelMappingChannels = map[string]map[string]string{"test-model": {"native-model": "native"}}
			if mappedFirst {
				attempt.Upstream.ModelMappingChannels["test-model"]["bad-model"] = "unsupported"
			}
			builds := 0
			attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
				builds++
				if up.ServiceType != "responses" {
					return nil, &types.UnsupportedProtocolError{Err: errors.New("目标协议无法处理压缩窗口")}
				}
				if got := config.ResolveUpstreamModel(attempt.RequestedModel, up); got != "native-model" {
					t.Fatalf("映射应保持单跳目标模型，实际为 %s", got)
				}
				return http.NewRequestWithContext(c.Request.Context(), http.MethodPost, up.BaseURL, nil)
			}
			result := attempt.TryWithModelMappingFailover()
			require.False(t, !result.Handled || result.SuccessKey != "native-key" || result.Health != channelHealthNeutral || builds != 2, "应继续原生目标且源渠道健康中性: builds=%d result=%+v", builds, result)
		})
	}
}

func TestChannelHealth_Ignore429(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ignore  bool
		recover bool
		sends   int
		fails   int
	}{
		{"默认长冷却不重试", false, false, 1, 0},
		{"无视长冷却直到第三次成功", true, true, 3, 2},
		{"不可重试的配额错误不进入下一轮", true, false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			rs := newRecordingServerWithRetryAfter(t, "600", func(seq int, _ *http.Request, _ string) (int, string) {
				if seq >= 2 {
					return http.StatusOK, `{}`
				}
				if tc.ignore && !tc.recover {
					return http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`
				}
				return http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error"}}`
			})
			attempt := newHealthAttempt(env, rs.server.URL, []string{"test-key"})
			attempt.Upstream.Ignore429 = tc.ignore
			result := attempt.TryWithModelMappingFailover()
			require.Equal(t, tc.sends, rs.requestCount())
			require.Equal(t, tc.recover, result.Handled)
			require.False(t, result.AbortFailover)
			if tc.recover {
				require.Equal(t, channelHealthSuccess, result.Health)
			} else {
				require.NotNil(t, result.FailoverError)
				require.Equal(t, http.StatusTooManyRequests, result.FailoverError.Status)
				require.Equal(t, channelHealthNeutral, result.Health)
			}
			require.Equal(t, tc.ignore, len(env.cfgManager.UpstreamCooldowns()) == 0)
			up := attempt.Upstream
			stats := env.metricsManager.ToResponseMultiURL(0, up.GetAllBaseURLs(), up.APIKeys, 0, up.HistoricalAPIKeys)
			require.EqualValues(t, tc.fails, stats.FailureCount)
		})
	}
}

func TestIgnore429_RotateBeforeRetry(t *testing.T) {
	if testing.Short() {
		t.Skip("包含渠道切换和限流等待")
	}
	env := newHealthAttemptEnv(t)
	rs := newRecordingServer(t, func(seq int, req *http.Request, _ string) (int, string) {
		if seq >= 4 {
			return http.StatusOK, `{}`
		}
		if req.Header.Get("x-api-key") == "exhausted" {
			return http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`
		}
		return http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error"}}`
	})
	for _, keys := range [][]string{{"exhausted", "first"}, {"second"}} {
		up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: rs.server.URL, APIKeys: keys}}
		up.Name, up.Status, up.Ignore429 = keys[0], config.ChannelStatusActive, true
		registerHealthUpstream(t, env.cfgManager, up)
	}
	c := newAttemptTestContext(t.Context())
	kind := scheduler.ChannelKindMessages
	var success string
	HandleMultiChannelFailover(c, &config.EnvConfig{LogLevel: "error"}, env.channelScheduler, kind, "messages", "", "test-model", true,
		func(selection *scheduler.SelectionResult) UpstreamAttemptResult {
			attempt := newTestUpstreamAttempt(env, selection.Upstream)
			attempt.Context = c
			attempt.LogContext.ChannelIndex = selection.ChannelIndex
			return attempt.TryWithModelMappingFailover()
		}, func(_ *scheduler.SelectionResult, result UpstreamAttemptResult) {
			success = result.SuccessKey
		}, func(_ *ProxyContext, _ *FailoverError, err error) {
			t.Fatalf("应在第二轮成功: %v", err)
		})
	for index := range 2 {
		require.Zero(t, env.channelScheduler.GetChannelInFlight(kind, index))
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	var keys []string
	for _, header := range rs.headers {
		keys = append(keys, header.Get("x-api-key"))
	}
	require.Len(t, keys, 5)
	require.ElementsMatch(t, []string{"exhausted", "first", "second"}, keys[:3])
	require.ElementsMatch(t, []string{"first", "second"}, keys[3:])
	require.Equal(t, keys[4], success)
}

func TestIgnore429_CancelBetweenRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		c := newAttemptTestContext(ctx)
		c.startRateLimitRounds()
		rounds := c.State.rateLimits
		rounds.schedule(rateLimitTarget{channelID: "channel"}, "key", 0)
		require.False(t, rounds.advance(c))
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	})
}

func BenchmarkIgnore429_CandidateRotation(b *testing.B) {
	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{APIKeys: []string{"first", "second"}}}
	target := rateLimitTarget{channelID: "channel", model: "test-model", baseURL: "https://example.test"}
	b.ReportAllocs()
	for b.Loop() {
		var rounds rateLimitRetries
		rounds.schedule(target, "first", 0)
		state := newCandidateRetryState(len(up.APIKeys))
		state.restrictToRateLimited(up, target.baseURL, rounds.next[target])
	}
}

func newHealthAttemptEnv(t *testing.T) *healthAttemptEnv {
	t.Helper()
	cfgManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { _ = cfgManager.Close() })

	metricsManager := metrics.NewMetricsManager()
	t.Cleanup(metricsManager.Stop)

	channelScheduler := scheduler.NewChannelScheduler(cfgManager, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindMessages: metricsManager}, nil, nil)
	t.Cleanup(channelScheduler.Stop)

	return &healthAttemptEnv{
		t:                t,
		cfgManager:       cfgManager,
		metricsManager:   metricsManager,
		channelScheduler: channelScheduler,
	}
}

// newHealthAttempt 构造一个指向 httptest 上游的 UpstreamAttempt。
func newHealthAttempt(env *healthAttemptEnv, serverURL string, keys []string) UpstreamAttempt {
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: serverURL, APIKeys: keys}}
	registerHealthUpstream(env.t, env.cfgManager, upstream)
	return newTestUpstreamAttempt(env, upstream)
}

func newTestUpstreamAttempt(env *healthAttemptEnv, upstream *config.UpstreamConfig) UpstreamAttempt {
	return UpstreamAttempt{
		Context:          newAttemptTestContext(context.Background()),
		EnvConfig:        &config.EnvConfig{LogLevel: "error"},
		ConfigManager:    env.cfgManager,
		ChannelScheduler: env.channelScheduler,
		Kind:             scheduler.ChannelKindMessages,
		MetricsManager:   env.metricsManager,
		Upstream:         upstream,
		RequestedModel:   "test-model",
		URLResults:       BuildDefaultURLResults(upstream.GetAllBaseURLs()),
		NextAPIKey: func(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
			for _, key := range up.APIKeys {
				if !failedKeys[key] {
					return key, nil
				}
			}
			return "", errors.New("没有可用密钥")
		},
		BuildRequest: func(_ *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, up.BaseURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("x-api-key", apiKey)
			return req, nil
		},
		HandleSuccess: func(c *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, _ string) (*types.Usage, error) {
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return nil, err
			}
			writeProxyTestData(c, http.StatusOK, "application/json", body)
			return &types.Usage{}, nil
		},
	}
}

func TestExtendedHeaderTimeoutUsesFinalBody(t *testing.T) {
	settings := config.DefaultEnvConfig()
	for _, tc := range []struct {
		service, body string
		high          bool
	}{
		{"openai", `{"reasoning_effort":"xhigh"}`, true},
		{"openai", `{"reasoning_effort":"medium","reasoning":{"effort":"high"}}`, false},
		{"responses", `{"reasoning":{"effort":"max"}}`, true},
		{"responses", `{"reasoning":{"effort":"auto"}}`, false},
		{"responses", `{"model":"high","input":[{"reasoning":{"effort":"high"}}]}`, false},
		{"claude", `{"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`, true},
		{"claude", `{"thinking":{"type":"disabled"},"output_config":{"effort":"high"}}`, false},
		{"claude", `{"thinking":{"type":"enabled","budget_tokens":8192}}`, true},
		{"gemini", `{"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}}`, true},
		{"gemini", `{"generationConfig":{"thinkingConfig":{"thinkingLevel":"low","thinkingBudget":8192}}}`, false},
		{"gemini", `{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}}`, true},
		{"gemini", `{"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}}}`, false},
		{"openai", `{"reasoning_effort":"unknown"}`, false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		upstreamreq.SetReplayableBody(req, []byte(tc.body))
		original := req.Body
		want := time.Duration(0)
		if tc.high {
			want = 600 * time.Second
		}
		require.Equal(t, want, extendedHeaderTimeout(req, tc.service, settings), tc.body)
		require.Same(t, original, req.Body)
		body, ok := upstreamreq.BufferedBytes(req)
		require.True(t, ok)
		require.Equal(t, tc.body, string(body))
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	upstreamreq.SetReplayableBody(req, []byte(`{"reasoning_effort":"high"}`))
	for _, limit := range []int{0, 30, 120} {
		settings.HighReasoningHeaderTimeout = limit
		require.Zero(t, extendedHeaderTimeout(req, "openai", settings))
	}
}

func TestStreamHeaderWait_ResponsesWithImageToolAndQuickTest(t *testing.T) {
	if testing.Short() {
		t.Skip("等待本地上游响应头超时")
	}
	for _, tc := range []struct {
		name      string
		quickTest bool
		override  time.Duration
	}{
		{"Responses 声明生图工具仍使用高强度等待", false, 10 * time.Minute},
		{"高强度能力探测仍使用普通等待", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			a := newHealthAttempt(newHealthAttemptEnv(t), server.URL, []string{"key-a", "key-b"})
			a.IsStream = true
			a.EnvConfig = config.DefaultEnvConfig()
			// 直接缩短测试环境的秒数，不改生产配置校验范围。
			a.EnvConfig.ResponseHeaderTimeout = 1
			a.EnvConfig.HighReasoningHeaderTimeout = 2
			a.RequestTimeoutOverride = tc.override
			a.Upstream.ServiceType = "responses"
			body := `{"stream":true,"reasoning":{"effort":"xhigh"},"tools":[{"type":"image_generation"}]}`
			if tc.quickTest {
				a.Context.Request.Header.Set("X-Proxy-Purpose", "quick_test")
				body = `{"stream":true,"reasoning":{"effort":"high"}}`
			} else {
				a.AllowModelFailover = true
				a.Upstream.ModelMapping = map[string][]string{a.RequestedModel: {"one", "two"}}
			}
			a.Context.State.quickTest = IsQuickTestRequest(a.Context, []byte(body))
			a.BuildRequest = func(_ *ProxyContext, up *config.UpstreamConfig, _ string) (*http.Request, error) {
				return http.NewRequest(http.MethodPost, up.BaseURL, strings.NewReader(body))
			}
			result := a.TryWithModelMappingFailover()
			require.True(t, httpclient.IsWaitHeaderTimeout(result.LastError), "%v", result.LastError)
			require.Equal(t, !tc.quickTest, errors.Is(result.LastError, errExtendedHeaderTimeout))
			require.Equal(t, !tc.quickTest, result.AbortFailover)
			require.NotNil(t, result.FailoverError)
			require.Equal(t, http.StatusGatewayTimeout, result.FailoverError.Status)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestExtendedHeaderWaitStopsFailoverOnClientTimeout(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusEarlyHints)
		<-r.Context().Done()
	}))
	defer server.Close()
	a := newHealthAttempt(newHealthAttemptEnv(t), server.URL, []string{"key-a", "key-b"})
	a.EnvConfig = config.DefaultEnvConfig()
	a.EnvConfig.EnableRequestLogs = false
	a.EnvConfig.RequestTimeout = 500
	a.AllowModelFailover = true
	a.Upstream.ModelMapping = map[string][]string{a.RequestedModel: {"one", "two"}}
	a.Upstream.ServiceType = "claude"
	a.BuildRequest = func(_ *ProxyContext, up *config.UpstreamConfig, _ string) (*http.Request, error) {
		return http.NewRequest(http.MethodPost, up.BaseURL, strings.NewReader(`{"output_config":{"effort":"high"}}`))
	}
	result := a.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, errExtendedHeaderTimeout)
	require.True(t, result.AbortFailover)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.Equal(t, http.StatusGatewayTimeout, result.FailoverError.Status)
	require.EqualValues(t, 1, calls.Load())
	HandleAllKeysFailed(a.Context, true, result.FailoverError, result.LastError, a.APIType)
	require.Equal(t, http.StatusGatewayTimeout, a.Context.Writer.Status())
}

// 场景：最终成功（包括前面有候选失败）→ channelHealthSuccess。
func TestUpstreamAttemptHealthSuccessAfterCandidateFailure(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == "key-a" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	result := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"}).TryWithModelMappingFailover()

	require.Falsef(t, !result.Handled || result.SuccessKey != "key-b", "期望 key-b 成功，实际 Handled=%v SuccessKey=%q LastError=%v", result.Handled, result.SuccessKey, result.LastError)
	require.False(t, result.Health != channelHealthSuccess, "Health = %v, want channelHealthSuccess（最终成功，前面候选失败不影响）", result.Health)
}

func TestBuildFailure_OnlySentCandidatesAffectHealth(t *testing.T) {
	for _, tc := range []struct {
		name, sentKey string
	}{
		{"all-local", ""},
		{"local-first", "key-b"},
		{"upstream-first", "key-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			server := newRecordingServer(t, func(int, *http.Request, string) (int, string) {
				return http.StatusBadGateway, `{"error":{"message":"bad gateway"}}`
			})
			a := newHealthAttempt(env, server.server.URL, []string{"key-a", "key-b"})
			build := a.BuildRequest
			buildErr := errors.New("本地构建失败")
			var selected []string
			a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
				selected = append(selected, key)
				if key != tc.sentKey {
					return nil, buildErr
				}
				return build(c, up, key)
			}
			result := a.TryWithModelMappingFailover()
			require.Equal(t, []string{"key-a", "key-b"}, selected)
			require.True(t, result.Attempted)
			require.False(t, result.Handled)
			require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
			for _, key := range selected {
				if key != tc.sentKey {
					require.Nil(t, env.metricsManager.GetKeyMetrics(server.server.URL, key, 0))
				}
			}
			if tc.sentKey == "" {
				require.Zero(t, server.requestCount())
				require.ErrorIs(t, result.LastError, buildErr)
				require.Nil(t, result.FailoverError)
				require.Equal(t, channelHealthNeutral, result.Health)
				return
			}
			require.Equal(t, 1, server.requestCount())
			require.Equal(t, tc.sentKey, server.headerAt(0).Get("x-api-key"))
			require.ErrorContains(t, result.LastError, "502")
			require.NotNil(t, result.FailoverError)
			require.Equal(t, http.StatusBadGateway, result.FailoverError.Status)
			require.Equal(t, channelHealthFailure, result.Health)
		})
	}
}

// 场景：可重试的真实故障耗尽渠道内候选 → channelHealthFailure。
func TestUpstreamAttemptHealthFailureWhenCandidatesExhausted(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
	}))
	defer server.Close()

	result := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"}).TryWithModelMappingFailover()

	require.False(t, result.Handled, "Handled = true, want false（可重试故障应交外层换渠道）")
	require.False(t, result.Health != channelHealthFailure, "Health = %v, want channelHealthFailure（真实故障耗尽候选）", result.Health)
}

func TestStreamDisconnect_DoesNotPenalizeKeyOrReplayCommittedResponse(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed=%t", committed), func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", "1024")
				_, _ = io.WriteString(w, "data: {}\n\n")
			}))
			defer server.Close()
			attempt := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"})
			attempt.EnvConfig = config.DefaultEnvConfig()
			attempt.IsStream = true
			var failedURLs []string
			attempt.MarkURLFailure = func(url string) { failedURLs = append(failedURLs, url) }
			attempt.HandleSuccess = func(c *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, _ string) (*types.Usage, error) {
				data, err := io.ReadAll(resp.Body)
				if committed {
					writeProxyTestData(c, http.StatusOK, "text/event-stream", data)
				}
				return nil, err
			}
			result := attempt.TryWithModelMappingFailover()
			require.ErrorIs(t, result.LastError, io.ErrUnexpectedEOF)
			require.True(t, result.Attempted)
			require.Equal(t, committed, result.Handled)
			require.Equal(t, channelHealthFailure, result.Health)
			require.Equal(t, []string{server.URL}, failedURLs)
			require.Equal(t, int32(1), calls.Load())
			key, err := env.cfgManager.GetNextAPIKey(attempt.Upstream, nil, "messages")
			require.NoError(t, err)
			require.Equal(t, "key-a", key)
			if m := env.metricsManager.GetKeyMetrics(server.URL, key, 0); m != nil {
				require.Zero(t, m.FailureCount)
			}
		})
	}
}

// 场景：不可重试的请求参数错误（413）→ 中性 + 返回该协议错误。
func TestUpstreamAttemptHealthNeutralOnNonRetryable4xx(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":{"message":"payload too large"}}`))
	}))
	defer server.Close()

	result := newHealthAttempt(env, server.URL, []string{"key-a"}).TryWithModelMappingFailover()

	require.True(t, result.Handled, "Handled = false, want true（413 应写回客户端后结束）")
	require.False(t, result.Health != channelHealthNeutral, "Health = %v, want channelHealthNeutral（请求参数错误与渠道健康无关）", result.Health)
}

// 场景：内容审核拒绝 → 中性（即使开启了跨渠道审核转移，也不计渠道失败）。
func TestUpstreamAttemptHealthNeutralOnContentPolicyRejection(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"content_policy_violation","message":"content policy"}}`))
	}))
	defer server.Close()

	attempt := newHealthAttempt(env, server.URL, []string{"key-a"})
	attempt.LogContext.AllowContentPolicyChannelFailover = true
	result := attempt.TryWithModelMappingFailover()

	// 内容审核错误体被识别为不可重试；多渠道可用时换渠道（Handled=false）。
	require.False(t, result.Health != channelHealthNeutral, "Health = %v, want channelHealthNeutral（内容审核拒绝不计渠道故障）", result.Health)
}

// 场景：客户端明确取消 → 中性 + 立即停止。
func TestUpstreamAttemptHealthNeutralOnClientCancel(t *testing.T) {
	env := newHealthAttemptEnv(t)
	// 服务端挂起直到客户端取消（context 传播到上游请求）。
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(release)
	}))
	defer server.Close()
	defer func() {
		select {
		case <-release:
		default:
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	attempt := newHealthAttempt(env, server.URL, []string{"key-a"})
	attempt.Context = newAttemptTestContext(ctx)
	go func() {
		<-release
		cancel()
	}()
	// 请求进入服务端后取消。
	connected := make(chan struct{})
	attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
		select {
		case <-connected:
		default:
			close(connected)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.BaseURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-api-key", apiKey)
		return req, nil
	}
	go func() {
		<-connected
		// 上游收到请求即取消客户端 context。
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	result := attempt.TryWithModelMappingFailover()

	require.True(t, result.Handled, "Handled = false, want true（取消后应立即停止）")
	require.False(t, result.Health != channelHealthNeutral, "Health = %v, want channelHealthNeutral（客户端取消中性）", result.Health)
}

// 场景：本地配置错误（渠道代理无效）→ 中性 + 显式错误。
func TestUpstreamAttemptHealthNeutralOnLocalConfigError(t *testing.T) {
	env := newHealthAttemptEnv(t)
	// 渠道级 custom 代理指向非法 URL：prepareAllKeys 解析失败。
	attempt := newHealthAttempt(env, "https://unused.example.com", []string{"key-a"})
	attempt.Upstream.ProxyMode = config.ProxyModeCustom
	attempt.Upstream.ProxyURL = "://invalid-proxy"

	result := attempt.TryWithModelMappingFailover()

	require.False(t, result.LastError == nil, "LastError = nil, want 显式本地配置错误")
	require.False(t, result.Health != channelHealthNeutral, "Health = %v, want channelHealthNeutral（本地错误不计上游故障）", result.Health)
}

func TestUpstreamAttempt_InvalidConversionOptionsAreNeutral(t *testing.T) {
	env := newHealthAttemptEnv(t)
	attempt := newHealthAttempt(env, "https://unused.example.com", []string{"key-a", "key-b"})
	builds := 0
	attempt.BuildRequest = func(_ *ProxyContext, up *config.UpstreamConfig, _ string) (*http.Request, error) {
		builds++
		options := up.ConversionOptions()
		options.ReasoningOutputMode = "invalid"
		return nil, conversion.ValidateConversionReasoning(options)
	}
	result := attempt.TryWithModelMappingFailover()
	require.False(t, builds != 1 || !result.Handled || result.Health != channelHealthNeutral || attempt.Context.Writer.Status() != http.StatusInternalServerError, "本地转换配置错误必须 500 中性终止且不能换 Key 重试: builds=%d result=%+v", builds, result)
	for _, key := range attempt.Upstream.APIKeys {
		if got := env.metricsManager.GetKeyMetrics(attempt.Upstream.BaseURL, key, 0); got != nil && got.FailureCount != 0 {
			t.Fatalf("本地转换配置错误不能计入 Key 健康: %+v", got)
		}
	}
}

// 场景：模型容量错误（不可重试 413 类同候选重试耗尽）→ 中性。
func TestUpstreamAttemptHealthNeutralOnModelCapacityExhausted(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"selected model is at capacity"}}`))
	}))
	defer server.Close()

	result := newHealthAttempt(env, server.URL, []string{"key-a"}).TryWithModelMappingFailover()

	// 容量错误按中性处理（同候选重试耗尽后 Key 排除，最终交外层）。
	require.False(t, result.Health != channelHealthNeutral, "Health = %v, want channelHealthNeutral（模型容量错误中性）", result.Health)
}
