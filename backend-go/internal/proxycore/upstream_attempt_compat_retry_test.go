// 本文件锁定 tryWithAllKeys 主循环中"同候选兼容性重试"与"quota 降级"的行为契约：
// prompt_cache_key 不支持 → 移除字段同 key 重试一次；
// 模型满载 → 同 BaseURL+Key 重试一次；
// Responses 渠道内容审核误判 → 请求体等价 Unicode 转义后重试一次；
// quota 相关失败 → 成功后对该 key 执行降级。
// 改动主循环前先跑本文件，防止重试语义漂移。
package proxycore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/metrics"
)

// compatRetryHarness 聚合主循环测试所需的最小依赖。
type compatRetryHarness struct {
	cfgManager       *config.ConfigManager
	metricsManager   *metrics.MetricsManager
	channelScheduler *scheduler.ChannelScheduler
}

func newCompatRetryHarness(t *testing.T) *compatRetryHarness {
	t.Helper()
	cfgManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err, "创建配置管理器失败: %v", err)
	t.Cleanup(func() { _ = cfgManager.Close() })

	newMetrics := func() *metrics.MetricsManager {
		m := metrics.NewMetricsManager()
		t.Cleanup(m.Stop)
		return m
	}
	// 五种 kind 都要提供：主循环会按 attempt 的 kind 取用指标管理器。
	messages := newMetrics()
	responses := newMetrics()
	gemini := newMetrics()
	chat := newMetrics()
	images := newMetrics()

	channelScheduler := scheduler.NewChannelScheduler(cfgManager, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages:  messages,
		scheduler.ChannelKindResponses: responses,
		scheduler.ChannelKindGemini:    gemini,
		scheduler.ChannelKindChat:      chat,
		scheduler.ChannelKindImages:    images,
	}, nil, nil)
	t.Cleanup(channelScheduler.Stop)

	return &compatRetryHarness{cfgManager: cfgManager, metricsManager: messages, channelScheduler: channelScheduler}
}

// rotatingKeySelector 按 APIKeys 顺序轮换，跳过已失败的 key（模拟真实 NextAPIKey）。
func rotatingKeySelector(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
	for _, key := range up.APIKeys {
		if !failedKeys[key] {
			return key, nil
		}
	}
	return "", errors.New("没有可用密钥")
}

func readRequestBodyBytes(c *ProxyContext) []byte {
	body, _ := io.ReadAll(c.Request.Body)
	return body
}

// recordingServer 记录收到的原始请求体并按序返回预设响应。
type recordingServer struct {
	server  *httptest.Server
	mu      sync.Mutex
	bodies  []string
	headers []http.Header
}

func newRecordingServer(t *testing.T, respond func(seq int, r *http.Request, body string) (int, string)) *recordingServer {
	t.Helper()
	// 仅核对重试额度时，显式消除 429 缺省退避的随机等待。
	return newRecordingServerWithRetryAfter(t, "0", respond)
}

func newRecordingServerWithRetryAfter(t *testing.T, retryAfter string, respond func(int, *http.Request, string) (int, string)) *recordingServer {
	t.Helper()
	rs := &recordingServer{}
	rs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rs.mu.Lock()
		seq := len(rs.bodies)
		rs.bodies = append(rs.bodies, string(raw))
		rs.headers = append(rs.headers, r.Header.Clone())
		rs.mu.Unlock()
		status, payload := respond(seq, r, string(raw))
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(rs.server.Close)
	return rs
}

func (rs *recordingServer) requestCount() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.bodies)
}

func (rs *recordingServer) bodyAt(i int) string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.bodies[i]
}

func (rs *recordingServer) headerAt(i int) http.Header {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.headers[i]
}

func runAttempt(h *compatRetryHarness, t *testing.T, upstream *config.UpstreamConfig, buildRequest func(*ProxyContext, *config.UpstreamConfig, string) (*http.Request, error), handleSuccess func(*ProxyContext, *http.Response, *config.UpstreamConfig, string) (*types.Usage, error)) UpstreamAttemptResult {
	t.Helper()
	return runConfiguredAttempt(t, UpstreamAttempt{
		Context:          newAttemptTestContext(context.Background()),
		EnvConfig:        &config.EnvConfig{LogLevel: "error"},
		ConfigManager:    h.cfgManager,
		ChannelScheduler: h.channelScheduler,
		Kind:             scheduler.ChannelKindMessages,
		MetricsManager:   h.metricsManager,
		Upstream:         upstream,
		RequestedModel:   "requested-model",
		URLResults:       BuildDefaultURLResults(upstream.GetAllBaseURLs()),
		NextAPIKey:       rotatingKeySelector,
		BuildRequest:     buildRequest,
		HandleSuccess:    handleSuccess,
	})
}

func successRecorder(successKeys *[]string) func(*ProxyContext, *http.Response, *config.UpstreamConfig, string) (*types.Usage, error) {
	return func(_ *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); err != nil {
			return nil, err
		}
		*successKeys = append(*successKeys, apiKey)
		return &types.Usage{}, nil
	}
}

// TestPromptCacheKeyUnsupportedStripsFieldAndRetriesSameKey 锚点：首次明确拒绝
// prompt_cache_key 时，移除字段后用同一渠道、同一 key 重试一次并记住能力。
func TestPromptCacheKeyUnsupportedStripsFieldAndRetriesSameKey(t *testing.T) {
	h := newCompatRetryHarness(t)
	rs := newRecordingServer(t, func(seq int, r *http.Request, body string) (int, string) {
		if r.Header.Get("x-prompt-cache-key") != "" {
			return http.StatusBadRequest, `{"error":{"message":"unsupported parameter","param":"prompt_cache_key"}}`
		}
		return http.StatusOK, `{"ok":true}`
	})

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: rs.server.URL, APIKeys: []string{"key-a"}, ID: "up-1", Name: "compat-test"}}
	var successKeys []string

	result := runAttempt(h, t, upstream,
		func(_ *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, up.BaseURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("x-api-key", apiKey)
			if !up.DisablePromptCacheKey {
				req.Header.Set("x-prompt-cache-key", "cache-scope")
			}
			return req, nil
		},
		successRecorder(&successKeys))

	require.Falsef(t, !result.Handled || result.SuccessKey != "key-a", "Handled=%v SuccessKey=%q, want 同一 key 重试后成功", result.Handled, result.SuccessKey)
	if n := rs.requestCount(); n != 2 {
		t.Fatalf("上游请求数 = %d, want 2（首次拒绝 + 移除字段重试）", n)
	}
	require.False(t, rs.headerAt(0).Get("x-prompt-cache-key") == "", "首次请求应携带 prompt_cache_key")
	require.False(t, rs.headerAt(1).Get("x-prompt-cache-key") != "", "重试请求应已移除 prompt_cache_key")
	require.False(t, len(successKeys) != 1 || successKeys[0] != "key-a", "成功 key = %v, want [key-a]", successKeys)
}

// TestModelCapacityErrorRetriesSameCandidateOnce 锚点：模型满载不计入 Key 失败，
// 使用同一 BaseURL+Key 重试一次；仍满载才放弃该 key。
func TestModelCapacityErrorRetriesSameCandidateOnce(t *testing.T) {
	checkSameCandidateRetry(t, http.StatusServiceUnavailable, `{"error":{"type":"overloaded_error","message":"selected model is at capacity"}}`)
}

func TestRateLimit429RetriesSameCandidateOnce(t *testing.T) {
	checkSameCandidateRetry(t, http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error","message":"Rate limit exceeded, please slow down"}}`)
}

func checkSameCandidateRetry(t *testing.T, status int, failure string) {
	t.Helper()
	h := newCompatRetryHarness(t)
	rs := newRecordingServer(t, func(seq int, _ *http.Request, _ string) (int, string) {
		if seq == 0 {
			return status, failure
		}
		return http.StatusOK, `{"ok":true}`
	})
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: rs.server.URL, APIKeys: []string{"key-a"}, Name: t.Name()}}
	var successKeys []string
	result := runAttempt(h, t, upstream,
		func(_ *ProxyContext, up *config.UpstreamConfig, _ string) (*http.Request, error) {
			return http.NewRequest(http.MethodPost, up.BaseURL, nil)
		}, successRecorder(&successKeys))
	require.True(t, result.Handled)
	require.Equal(t, "key-a", result.SuccessKey)
	require.Equal(t, []string{"key-a"}, successKeys)
	require.Equal(t, 2, rs.requestCount())
}

// TestContentPolicyEscapeRetryOnResponsesChannel 锚点：Responses 渠道把请求正文中的
// 审核错误码原文误判为拦截时，保持 JSON 值不变改用 Unicode 转义重试一次。
func TestContentPolicyEscapeRetryOnResponsesChannel(t *testing.T) {
	h := newCompatRetryHarness(t)
	const marker = "sensitive_words_detected"
	policyBody := `{"error":{"code":"` + marker + `"}}`
	rs := newRecordingServer(t, func(seq int, r *http.Request, body string) (int, string) {
		if strings.Contains(body, marker) {
			return http.StatusBadRequest, policyBody
		}
		return http.StatusOK, `{"ok":true}`
	})

	requestBody := []byte(`{"model":"m","input":[{"role":"user","content":"介绍一下 ` + marker + ` 的由来"}]}`)
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: rs.server.URL, APIKeys: []string{"key-a"}, ServiceType: "responses", Name: "escape-test"}}
	var successKeys []string

	attempt := runConfiguredAttempt(t, UpstreamAttempt{
		Context:          newAttemptTestContext(context.Background()),
		EnvConfig:        &config.EnvConfig{LogLevel: "error"},
		ConfigManager:    h.cfgManager,
		ChannelScheduler: h.channelScheduler,
		Kind:             scheduler.ChannelKindResponses,
		MetricsManager:   h.metricsManager,
		Upstream:         upstream,
		RequestedModel:   "requested-model",
		RequestBody:      requestBody,
		URLResults:       BuildDefaultURLResults(upstream.GetAllBaseURLs()),
		NextAPIKey:       rotatingKeySelector,
		BuildRequest: func(c *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			// 从 gin context 读体：转义重试会经 RestoreRequestBody 替换它，
			// 这样才能验证"等价转义后的请求体"真正发往上游。
			req, err := http.NewRequest(http.MethodPost, up.BaseURL, nil)
			if err != nil {
				return nil, err
			}
			req.Body = io.NopCloser(strings.NewReader(string(readRequestBodyBytes(c))))
			return req, nil
		},
		HandleSuccess: successRecorder(&successKeys),
	})

	require.Falsef(t, !attempt.Handled || attempt.SuccessKey != "key-a", "Handled=%v SuccessKey=%q, want 转义重试后成功", attempt.Handled, attempt.SuccessKey)
	if n := rs.requestCount(); n != 2 {
		t.Fatalf("上游请求数 = %d, want 2（原文被拒 + 转义重试）", n)
	}
	require.True(t, strings.Contains(rs.bodyAt(0), marker), "首次请求应包含审核错误码原文")
	require.False(t, strings.Contains(rs.bodyAt(1), marker), "重试请求不应再包含可被字节扫描误判的原文")
	var escaped map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(rs.bodyAt(1)), &escaped), "转义后请求体应为合法 JSON")
	require.False(t, len(successKeys) != 1, "成功次数 = %d, want 1", len(successKeys))
}

func TestCompatibilityRetry_CapacityAndRateLimitUseCandidateBudget(t *testing.T) {
	const rateLimit = `{"error":{"message":"Rate limit exceeded, please slow down"}}`
	for _, tc := range []struct {
		name                     string
		status                   int
		body, retryAfter, reason string
		retry, cooldown          bool
	}{
		{"capacity", http.StatusServiceUnavailable, `{"error":{"message":"selected model is at capacity"}}`, "", "model_capacity", true, false},
		{"rate-limit", http.StatusTooManyRequests, rateLimit, "0", "rate_limit", true, false},
		{"cooldown-beyond-queue-budget", http.StatusTooManyRequests, rateLimit, "120", "rate_limit", false, true},
		{"quota", http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota","message":"model is at capacity"}}`, "0", "quota", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			server := newRecordingServerWithRetryAfter(t, tc.retryAfter, func(seq int, _ *http.Request, _ string) (int, string) {
				if seq == 0 {
					return http.StatusBadRequest, `{"error":{"message":"prompt_cache_key is not supported"}}`
				}
				return tc.status, tc.body
			})
			a := newHealthAttempt(env, server.server.URL, []string{"key-a"})
			a.MarkURLFailure = func(string) { t.Fatal("容量与限流不应影响地址健康") }
			build := a.BuildRequest
			var observations []*availabilityObservation
			var disabled []bool
			a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
				observations = append(observations, currentAvailabilityObservation(c))
				disabled = append(disabled, up.DisablePromptCacheKey)
				return build(c, up, key)
			}
			result := a.TryWithModelMappingFailover()
			require.True(t, result.Attempted)
			require.False(t, result.Handled)
			require.Equal(t, channelHealthNeutral, result.Health)
			require.NotNil(t, result.FailoverError)
			require.Equal(t, tc.status, result.FailoverError.Status)
			admission := env.cfgManager.ChannelAdmission(a.Upstream)
			require.Len(t, admission, 1)
			require.Zero(t, admission[0].Running)
			require.Zero(t, admission[0].Queued)
			require.JSONEq(t, tc.body, string(result.FailoverError.Body))
			require.False(t, a.Context.Writer.Written())
			statuses := []int{http.StatusBadRequest, tc.status}
			if tc.retry {
				statuses = append(statuses, tc.status)
				require.Equal(t, []bool{false, true, true}, disabled)
			} else {
				require.Equal(t, []bool{false, true}, disabled)
			}
			if tc.cooldown {
				require.Positive(t, admission[0].CooldownUntil)
				require.NotEmpty(t, result.FailoverError.RetryAfter())
			} else {
				require.Zero(t, admission[0].CooldownUntil)
			}
			require.Len(t, observations, len(statuses))
			require.Equal(t, len(statuses), server.requestCount())
			ids := make(map[string]bool)
			for i, status := range statuses {
				obs := observations[i]
				require.NotNil(t, obs)
				require.True(t, obs.recorded)
				require.Equal(t, status != 0, obs.sent)
				require.Equal(t, status != 0, obs.responseHeadersMs != nil)
				require.NotEmpty(t, obs.attemptID)
				require.False(t, ids[obs.attemptID])
				ids[obs.attemptID] = true
				require.Equal(t, status, obs.upstreamStatusCode)
				if i == 0 {
					require.Equal(t, "invalid_request_error", obs.errorType)
					require.Contains(t, obs.body, "prompt_cache_key")
				} else {
					require.Equal(t, tc.reason, obs.errorType)
					require.JSONEq(t, tc.body, obs.body)
				}
				require.Equal(t, "key-a", obs.apiKey)
			}
			require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
			key := env.metricsManager.GetKeyMetrics(server.server.URL, "key-a", 0)
			require.NotNil(t, key)
			require.Zero(t, key.ActiveRequests)
			require.Zero(t, key.RequestCount)
			require.Zero(t, key.FailureCount)
			require.Zero(t, key.SuccessCount)
		})
	}
}

func TestCompatibilityRetry_MissingReasoningReturnsClientError(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := newRecordingServer(t, func(int, *http.Request, string) (int, string) {
		return http.StatusBadRequest, `{"error":{"message":"reasoning_content must be passed back in thinking mode"}}`
	})
	a := newHealthAttempt(env, server.server.URL, []string{"key-a", "key-b"})
	a.Upstream.ServiceType = "openai"
	historyErr := &types.ReasoningHistoryError{Message: "原始 reasoning_content 无法恢复"}
	build := a.BuildRequest
	builds := 0
	a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		if up.RequireReasoningContent {
			return nil, historyErr
		}
		return build(c, up, key)
	}
	result := a.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, historyErr)
	require.True(t, result.Handled)
	require.True(t, result.Attempted)
	require.Equal(t, http.StatusBadRequest, a.Context.Writer.Status())
	require.Equal(t, channelHealthNeutral, result.Health)
	require.Equal(t, 2, builds)
	require.Equal(t, 1, server.requestCount())
	require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
}

func TestCompatibilityRetry_RebuildFailureReplacesOriginalRejection(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := newRecordingServer(t, func(int, *http.Request, string) (int, string) {
		return http.StatusBadRequest, `{"error":{"message":"prompt_cache_key is not supported"}}`
	})
	a := newHealthAttempt(env, server.server.URL, []string{"key-a", "key-b"})
	build := a.BuildRequest
	body := &countedResponseBody{Reader: strings.NewReader("{}")}
	buildErr := errors.New("重建上游请求失败")
	builds := 0
	a.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		req, err := build(c, up, key)
		require.NoError(t, err)
		if up.DisablePromptCacheKey {
			req.Body = body
			return req, buildErr
		}
		return req, nil
	}
	result := a.TryWithModelMappingFailover()
	require.ErrorIs(t, result.LastError, buildErr)
	require.Nil(t, result.FailoverError)
	require.True(t, result.Attempted)
	require.False(t, result.Handled)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.True(t, body.closed)
	require.Equal(t, 2, builds)
	require.Equal(t, 1, server.requestCount())
	require.Zero(t, env.channelScheduler.GetChannelInFlight(a.Kind, 0))
	if key := env.metricsManager.GetKeyMetrics(server.server.URL, "key-a", 0); key != nil {
		require.Zero(t, key.FailureCount)
	}
}

func TestCompatibilityRetry_DisconnectReplacesOriginalRejection(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Prompt-Cache-Key") != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"unsupported parameter","param":"prompt_cache_key"}}`)
			return
		}
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":`)
	}))
	defer server.Close()
	attempt := newHealthAttempt(env, server.URL, []string{"key-a", "key-b"})
	attempt.RequestBody = []byte("{}")
	builds := 0
	attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, up.BaseURL, nil)
		if err != nil {
			return nil, err
		}
		if !up.DisablePromptCacheKey {
			req.Header.Set("X-Prompt-Cache-Key", "test")
		}
		return req, nil
	}
	result := attempt.TryWithModelMappingFailover()
	require.Equal(t, 2, builds)
	require.ErrorIs(t, result.LastError, io.ErrUnexpectedEOF)
	require.NotNil(t, result.FailoverError)
	require.Equal(t, http.StatusBadGateway, result.FailoverError.Status)
	require.NotContains(t, string(result.FailoverError.Body), "prompt_cache_key")
}

func TestTransportFailure_ClientReceivesGatewayError(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{&net.OpError{Op: "dial", Err: errors.New("private-address")}, http.StatusBadGateway},
		{&net.OpError{Op: "read", Err: context.DeadlineExceeded}, http.StatusGatewayTimeout},
	} {
		recorder := httptest.NewRecorder()
		c, _ := createProxyTestContext(recorder)
		HandleAllKeysFailed(c, false, upstreamNetworkFailure(tc.err), tc.err, "Messages")
		require.Equal(t, tc.status, recorder.Code)
		require.NotContains(t, recorder.Body.String(), "密钥")
		require.NotContains(t, recorder.Body.String(), "private-address")
	}
}

// TestQuotaFailureDeprioritizesKeyAfterSuccess 锚点：quota 相关失败在本次请求内
// 记为待降级候选，任一 key 成功后统一执行降级回调。
func TestQuotaFailureDeprioritizesKeyAfterSuccess(t *testing.T) {
	h := newCompatRetryHarness(t)
	rs := newRecordingServer(t, func(seq int, r *http.Request, body string) (int, string) {
		if r.Header.Get("x-api-key") == "key-a" {
			return http.StatusForbidden, `{"error":{"message":"insufficient credit"}}`
		}
		return http.StatusOK, `{"ok":true}`
	})

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: rs.server.URL, APIKeys: []string{"key-a", "key-b"}, Name: "quota-test"}}
	var successKeys []string
	var deprioritized []string

	result := runConfiguredAttempt(t, UpstreamAttempt{
		Context:          newAttemptTestContext(context.Background()),
		EnvConfig:        &config.EnvConfig{LogLevel: "error"},
		ConfigManager:    h.cfgManager,
		ChannelScheduler: h.channelScheduler,
		Kind:             scheduler.ChannelKindMessages,
		MetricsManager:   h.metricsManager,
		Upstream:         upstream,
		RequestedModel:   "requested-model",
		URLResults:       BuildDefaultURLResults(upstream.GetAllBaseURLs()),
		NextAPIKey:       rotatingKeySelector,
		BuildRequest: func(_ *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, up.BaseURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("x-api-key", apiKey)
			return req, nil
		},
		DeprioritizeKey: func(apiKey string) {
			deprioritized = append(deprioritized, apiKey)
		},
		HandleSuccess: successRecorder(&successKeys),
	})

	require.Falsef(t, !result.Handled || result.SuccessKey != "key-b", "Handled=%v SuccessKey=%q, want key-b 成功", result.Handled, result.SuccessKey)
	require.False(t, len(deprioritized) != 1 || deprioritized[0] != "key-a", "降级 key = %v, want [key-a]", deprioritized)
	require.False(t, len(successKeys) != 1 || successKeys[0] != "key-b", "成功 key = %v, want [key-b]", successKeys)
}
