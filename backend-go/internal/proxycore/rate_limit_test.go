package proxycore

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/storage/logger"
)

func TestRateLimit_DecisionsBeforeRebuild(t *testing.T) {
	for _, tc := range []struct {
		name, after, body string
		builds            int
		rejected          bool
	}{
		{"long", "120", `{"error":{"type":"rate_limit_error"}}`, 1, false},
		{"capacity", "120", `{"error":{"message":"selected model is at capacity"}}`, 1, false},
		{"quota", "0", `{"error":{"code":"insufficient_quota","message":"model is at capacity"}}`, 1, false},
		{"balance", "0", `{"error":{"type":"insufficient_balance"}}`, 1, false},
		{"client", "0", `{"error":{"code":"unsupported_client"}}`, 1, true},
		{"policy", "0", `{"error":{"code":"content_policy_violation"}}`, 1, true},
		{"ambiguous", "0", `{"error":{"message":"quota limit"}}`, 2, false},
		{"gemini", "0", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			server := newRecordingServerWithRetryAfter(t, tc.after, func(int, *http.Request, string) (int, string) {
				return http.StatusTooManyRequests, tc.body
			})
			attempt := newHealthAttempt(env, server.server.URL, []string{"key-a"})
			attempt.LogContext.Model = attempt.RequestedModel
			state := &logger.RequestLifecycle{}
			attempt.Context.State.lifecycle = state
			build, builds := attempt.BuildRequest, 0
			attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
				builds++
				return build(c, up, key)
			}
			result := attempt.TryWithModelMappingFailover()
			require.Equal(t, tc.builds, builds)
			require.Equal(t, tc.builds, server.requestCount())
			require.Equal(t, channelHealthNeutral, result.Health)
			require.False(t, result.Handled)
			require.Equal(t, tc.rejected, result.AbortFailover)
			require.False(t, attempt.Context.Writer.Written())
			require.NotNil(t, result.FailoverError)
			require.Equal(t, http.StatusTooManyRequests, result.FailoverError.Status)
			require.JSONEq(t, tc.body, string(result.FailoverError.Body))
			require.Error(t, result.LastError)
			require.NotContains(t, result.LastError.Error(), tc.body)
			sample := availabilitySample(attempt.Context, false, state.StatusCode, state.ErrorType, state.ErrorMessage)
			require.NotNil(t, sample)
			require.Equal(t, state.ErrorType, sample.Reason)
			switch {
			case tc.rejected:
				require.Equal(t, availability.Ignored, sample.Outcome)
				if tc.name == "policy" {
					require.Equal(t, "content_policy", sample.Reason)
				} else {
					require.Equal(t, "unsupported_client", sample.Reason)
				}
			case tc.name == "quota" || tc.name == "balance":
				require.Equal(t, availability.Credential, sample.Outcome)
				require.Equal(t, "quota", sample.Reason)
			default:
				require.Equal(t, "rate_limited", sample.Outcome)
			}
			seconds, err := strconv.Atoi(result.FailoverError.RetryAfter())
			require.NoError(t, err)
			switch tc.name {
			case "capacity":
				require.Greater(t, time.Until(time.UnixMilli(sample.CooldownUntil)), 110*time.Second)
				require.Greater(t, seconds, 110)
				require.LessOrEqual(t, seconds, 120)
				states := env.cfgManager.ChannelAdmission(attempt.Upstream)
				require.Len(t, states, 1)
				require.Empty(t, states[0].CooldownID)
			case "long":
				require.Greater(t, seconds, 10)
				require.LessOrEqual(t, seconds, 12)
			default:
				require.Zero(t, seconds)
			}
		})
	}
}

func TestRateLimit_ShortClientBudgetSkipsRetry(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := newRecordingServerWithRetryAfter(t, "20", func(int, *http.Request, string) (int, string) {
		return http.StatusTooManyRequests, `{"error":{"code":"rate_limit_exceeded"}}`
	})
	attempt := newHealthAttempt(env, server.server.URL, []string{"key-a"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	attempt.Context = newAttemptTestContext(ctx)
	build, builds := attempt.BuildRequest, 0
	attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, key string) (*http.Request, error) {
		builds++
		return build(c, up, key)
	}
	result := attempt.TryWithModelMappingFailover()
	require.NoError(t, ctx.Err())
	require.Equal(t, 1, builds)
	require.Equal(t, 1, server.requestCount())
	require.NotNil(t, result.FailoverError)
	require.Equal(t, http.StatusTooManyRequests, result.FailoverError.Status)
	require.ErrorContains(t, result.LastError, "cooldown_exceeds_budget")
}

func TestRateLimit_Keep429AcrossLocalCooldowns(t *testing.T) {
	for _, scenario := range []string{"key", "model", "channel"} {
		t.Run(scenario, func(t *testing.T) {
			env := newRunProxyTestEnv(t)
			require.NoError(t, env.cfgManager.SetFuzzyModeForProtocol("messages", scenario != "key"))
			server := newRecordingUpstreamServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"upstream detail"}}`))
			})
			up := config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "primary", BaseURL: server.URL(), APIKeys: []string{"key-a"}}}
			switch scenario {
			case "key":
				up.APIKeys = append(up.APIKeys, "key-b")
			case "model":
				up.ModelMapping = map[string][]string{"test-model": {"first", "second"}}
			case "channel":
				addTestUpstream(t, env, "other", server.URL(), "key-a")
			}
			added, err := env.cfgManager.AddChannel("messages", up)
			require.NoError(t, err)
			if scenario == "key" {
				// 第二个 Key 已被其他请求冷却，本轮只有第一个 Key 会收到真实响应。
				channels, _, err := env.cfgManager.GetChannelConfig("messages")
				require.NoError(t, err)
				ctx := env.cfgManager.UpstreamRequestContext(upstreamcontrol.WithScope(t.Context()), &channels[added.Index], "key-b")
				lease, _, _, err := upstreamcontrol.AcquireRequest(ctx)
				require.NoError(t, err)
				lease.RecordResponse(429, http.Header{"Retry-After": {"180"}})
				lease.Release()
			}
			rec := &specRecorder{}
			spec := rec.newSpec()
			call := func() *httptest.ResponseRecorder {
				return performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "test-access-key")
			}
			response := call()
			require.Equal(t, http.StatusTooManyRequests, response.Code)
			delay, err := strconv.Atoi(response.Header().Get("Retry-After"))
			require.NoError(t, err)
			require.Positive(t, delay)
			require.LessOrEqual(t, delay, 12)
			_, _, builds, _ := rec.snapshot()
			require.Equal(t, 1, builds, "已知冷却超出预算的候选不能再构建")
			if scenario == "key" {
				require.Contains(t, response.Body.String(), "upstream detail")
			} else {
				require.NotContains(t, response.Body.String(), "upstream detail")
			}
			// 新请求的剩余时间不足以等待当前冷却，纯本地拒绝仍返回 503。
			spec.PreRoute = func(c *ProxyContext, _ []byte, _, _ string, _ time.Time) bool {
				ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
				t.Cleanup(cancel)
				c.Request = c.Request.WithContext(ctx)
				return false
			}
			response = call()
			require.Equal(t, http.StatusServiceUnavailable, response.Code)
			require.Empty(t, response.Header().Get("Retry-After"))
			require.Len(t, server.receivedKeys(), builds)
		})
	}
}

func TestRateLimit_TransferOrStop(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
	}{
		{"insufficient_balance", http.StatusOK},
		{"rate_limit_exceeded", http.StatusOK},
		{"unsupported_client", http.StatusTooManyRequests},
		{"content_policy_violation", http.StatusTooManyRequests},
	} {
		t.Run(tc.code, func(t *testing.T) {
			env := newRunProxyTestEnv(t)
			require.NoError(t, env.cfgManager.SetFuzzyModeForProtocol("messages", true))
			server := newRecordingUpstreamServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-api-key") == "key-a" {
					w.Header().Set("Retry-After", "120")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":{"code":"` + tc.code + `"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			})
			addTestUpstream(t, env, "backup", server.URL(), "key-b")
			addTestUpstream(t, env, "primary", server.URL(), "key-a")
			spec := new(specRecorder).newSpec()
			response := performRunProxyRequest(t, env, spec, `{"model":"test-model"}`, "test-access-key")
			require.Equal(t, tc.status, response.Code)
			if tc.status == http.StatusOK {
				require.Equal(t, []string{"key-a", "key-b"}, server.receivedKeys())
				require.Empty(t, response.Header().Get("Retry-After"))
			} else {
				require.Equal(t, []string{"key-a"}, server.receivedKeys())
				require.NotEmpty(t, response.Header().Get("Retry-After"))
				require.NotContains(t, response.Body.String(), tc.code)
			}
		})
	}
}

func TestRateLimit_FinalRetryAfterOnlyOnSelectedFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := &FailoverError{Status: 429, Body: []byte(`{"error":{"message":"upstream detail"}}`), retryAt: time.Now().Add(5 * time.Second)}
		time.Sleep(1500 * time.Millisecond)
		for _, fuzzy := range []bool{false, true} {
			w := httptest.NewRecorder()
			c, _ := createProxyTestContext(w)
			HandleAllChannelsFailed(c, fuzzy, failure, nil, "Messages")
			require.Equal(t, 429, w.Code)
			require.Equal(t, "4", w.Header().Get("Retry-After"))
			if fuzzy {
				require.NotContains(t, w.Body.String(), "upstream detail")
			} else {
				require.JSONEq(t, string(failure.Body), w.Body.String())
			}
		}
		for _, local := range []error{upstreamcontrol.ErrQueueFull, upstreamcontrol.ErrQueueTimeout} {
			selected, last := mergeFailoverFailure(failure, nil, nil, local)
			w := httptest.NewRecorder()
			c, _ := createProxyTestContext(w)
			HandleAllKeysFailed(c, false, selected, last, "Messages")
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Empty(t, w.Header().Get("Retry-After"))
		}
		other, err := mergeFailoverFailure(failure, nil, &FailoverError{Status: 502}, nil)
		require.Error(t, err)
		require.Empty(t, other.RetryAfter())
		time.Sleep(4 * time.Second)
		require.Equal(t, "0", failure.RetryAfter())
	})
}
