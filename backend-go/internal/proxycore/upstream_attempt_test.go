package proxycore

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestUpstreamAttemptDisablesModelFailoverAfterFirstMapping(t *testing.T) {
	env := newHealthAttemptEnv(t)

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://example.com", APIKeys: []string{"test-key"}}, UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{
		"requested-model": {"first-model", "second-model"},
	}}}
	stopErr := errors.New("stop after observing mapped model")
	var resolvedModels []string

	result := runConfiguredAttempt(t, UpstreamAttempt{
		Context:            newAttemptTestContext(context.Background()),
		EnvConfig:          &config.EnvConfig{LogLevel: "error"},
		ConfigManager:      env.cfgManager,
		MetricsManager:     env.metricsManager,
		ChannelScheduler:   env.channelScheduler,
		Upstream:           upstream,
		RequestedModel:     "requested-model",
		AllowModelFailover: false,
		URLResults:         BuildDefaultURLResults(upstream.GetAllBaseURLs()),
		NextAPIKey: func(upstream *config.UpstreamConfig, _ map[string]bool) (string, error) {
			resolvedModels = append(resolvedModels, config.ResolveUpstreamModel("requested-model", upstream))
			return "", stopErr
		},
		BuildRequest: func(*ProxyContext, *config.UpstreamConfig, string) (*http.Request, error) {
			return nil, errors.New("unexpected build request")
		},
		HandleSuccess: func(*ProxyContext, *http.Response, *config.UpstreamConfig, string) (*types.Usage, error) {
			return nil, errors.New("unexpected success handler")
		},
	})

	require.False(t, result.Handled, "Handled = true, want false")
	require.ErrorIs(t, result.LastError, stopErr)
	require.False(t, result.Attempted)
	require.Equal(t, channelHealthNeutral, result.Health)
	require.False(t, len(resolvedModels) != 1 || resolvedModels[0] != "first-model", "实际尝试模型 = %v, want [first-model]", resolvedModels)
}

func TestUpstreamAttemptStopsModelFailoverOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result := runConfiguredAttempt(t, UpstreamAttempt{
		Context: newAttemptTestContext(ctx),
		Upstream: &config.UpstreamConfig{UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{
			"requested-model": {"first-model", "second-model"},
		}}},
		RequestedModel:     "requested-model",
		AllowModelFailover: true,
	})

	require.True(t, result.Handled, "Handled = false, want true")
	require.Falsef(t, !errors.Is(result.LastError, context.Canceled), "LastError = %v, want context.Canceled", result.LastError)
	require.False(t, result.SuccessKey != "" || result.FailoverError != nil || result.Usage != nil, "取消结果包含意外成功或故障转移数据: %+v", result)
}

func TestUpstreamAttemptBuildPreparedRequestClassifiesBuildError(t *testing.T) {
	buildErr := errors.New("build request failed")
	attempt := UpstreamAttempt{
		Context: newAttemptTestContext(context.Background()),
		BuildRequest: func(*ProxyContext, *config.UpstreamConfig, string) (*http.Request, error) {
			return nil, buildErr
		},
	}

	request, stage, err := attempt.buildPreparedAttemptRequest(&config.UpstreamConfig{}, "test-key")
	require.False(t, request != nil, "request = %v, want nil", request)
	require.False(t, stage != "build_request", "stage = %q, want build_request", stage)
	require.True(t, errors.Is(err, buildErr), "err = %v, want %v", err, buildErr)
}

func newAttemptTestContext(ctx context.Context) *ProxyContext {
	c := createProxyTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	return c
}

type countedResponseBody struct {
	io.Reader
	readBytes int
	closed    bool
}

func (body *countedResponseBody) Read(p []byte) (int, error) {
	n, err := body.Reader.Read(p)
	body.readBytes += n
	return n, err
}

func (body *countedResponseBody) Close() error {
	body.closed = true
	return nil
}

func TestConsumeResponse_ClosesBeforeReturningOrPanicking(t *testing.T) {
	for _, outcome := range []string{"success", "error", "panic"} {
		t.Run(outcome, func(t *testing.T) {
			body := &countedResponseBody{Reader: strings.NewReader("{}")}
			resp := &http.Response{StatusCode: http.StatusOK, Body: body}
			step := candidateAttempt{attempt: UpstreamAttempt{
				Context: newAttemptTestContext(t.Context()), EnvConfig: &config.EnvConfig{},
				HandleSuccess: func(_ *ProxyContext, _ *http.Response, _ *config.UpstreamConfig, _ string) (*types.Usage, error) {
					require.False(t, body.closed)
					switch outcome {
					case "panic":
						panic("delivery")
					case "error":
						return nil, io.ErrUnexpectedEOF
					}
					return &types.Usage{}, nil
				},
			}}
			if outcome == "panic" {
				require.PanicsWithValue(t, "delivery", func() { step.consumeResponse(resp) })
			} else {
				_, _, err := step.consumeResponse(resp)
				if outcome == "error" {
					require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				} else {
					require.NoError(t, err)
				}
			}
			require.True(t, body.closed)
		})
	}
}

func TestReadUpstreamErrorBodyLimitsAndCloses(t *testing.T) {
	gzipBody := func(text string) string {
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := io.WriteString(writer, text); err != nil {
			t.Fatal(err)
		}
		require.NoError(t, writer.Close())
		return compressed.String()
	}
	for _, test := range []struct {
		name     string
		body     string
		encoding string
		wantLen  int
		wantErr  bool
		tooLarge bool
	}{
		{"普通错误", `{"error":"failed"}`, "", len(`{"error":"failed"}`), false, false},
		{"正好达到读取上限", strings.Repeat("A", maxEnvelopeSniffBytes), "", maxEnvelopeSniffBytes, false, false},
		{"线上正文超限", strings.Repeat("A", maxEnvelopeSniffBytes+4096), "", 0, true, false},
		{"压缩错误", gzipBody(`{"error":"failed"}`), "gzip", len(`{"error":"failed"}`), false, false},
		{"解压后超限", gzipBody(strings.Repeat("A", maxEnvelopeSniffBytes+1)), "gzip", 0, true, true},
		{"损坏的压缩正文", "invalid gzip", "gzip", 0, true, false},
		{"不支持的压缩编码", "encoded", "unknown", 0, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &countedResponseBody{Reader: strings.NewReader(test.body)}
			resp := &http.Response{Header: make(http.Header), Body: reader}
			resp.Header.Set("Content-Encoding", test.encoding)
			got, err := readUpstreamErrorBody(resp)
			if (err != nil) != test.wantErr || len(got.body) != test.wantLen {
				t.Fatalf("读取结果长度=%d, err=%v，预期长度=%d, 错误=%v", len(got.body), err, test.wantLen, test.wantErr)
			}
			require.False(t, test.tooLarge && !errors.Is(err, codec.ErrDecompressedBodyTooLarge), "解压超限错误未保留: %v", err)
			require.Falsef(t, !reader.closed || reader.readBytes > maxEnvelopeSniffBytes+1, "未关闭或继续排空超限正文: closed=%v, readBytes=%d", reader.closed, reader.readBytes)
		})
	}
}

// truncatedBodyHandler 写出声明长度与实际不符的 400 响应：客户端
// io.ReadAll 读取时必然得到 unexpected EOF，模拟上游连接半途断开。
func truncatedBodyHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Length", "100")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"error":"truncated`))
	if hijacker, ok := w.(http.Hijacker); ok {
		if conn, _, err := hijacker.Hijack(); err == nil {
			_ = conn.Close() // 立即断开，制造 unexpected EOF
		}
	}
}

// TestUpstreamAttemptReadBodyErrorFailsOverToNextKey 锚点：错误响应体读取
// 失败必须按网络故障换 Key，不得把截断 body 用于错误分类或回给客户端。
func TestUpstreamAttemptReadBodyErrorFailsOverToNextKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		if key == "key-a" {
			truncatedBodyHandler(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	env := newHealthAttemptEnv(t)

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: server.URL, APIKeys: []string{"key-a", "key-b"}}}
	var successKeys []string

	attempt := newTestUpstreamAttempt(env, upstream)
	attempt.RequestedModel = "requested-model"
	attempt.HandleSuccess = func(_ *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
		if _, err := io.ReadAll(resp.Body); err != nil {
			return nil, err
		}
		successKeys = append(successKeys, apiKey)
		return &types.Usage{}, nil
	}
	result := runConfiguredAttempt(t, attempt)

	require.True(t, result.Handled, "Handled = false, want true（第二个 key 应成功）")
	require.False(t, result.SuccessKey != "key-b", "SuccessKey = %q, want key-b（读取失败应换 key 而非用截断 body 分类）", result.SuccessKey)
	require.False(t, len(successKeys) != 1 || successKeys[0] != "key-b", "实际成功 key = %v, want [key-b]", successKeys)
	require.False(t, result.LastError != nil, "LastError = %v, want nil", result.LastError)
}

// 切片 A 反证：HTTP 200 + JSON 错误信封必须按 Key 失败继续 failover，
// 不得当成功交给 HandleSuccess。
func TestUpstreamAttempt2xxErrorEnvelopeFailsOverToNextKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"error":{"message":"boom","type":"server_error","code":"internal"}}`))
	}))
	defer server.Close()

	env := newHealthAttemptEnv(t)

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: server.URL, APIKeys: []string{"key-a", "key-b"}}}
	handleSuccessCalls := 0

	attempt := newTestUpstreamAttempt(env, upstream)
	attempt.RequestedModel = "requested-model"
	attempt.HandleSuccess = func(_ *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
		handleSuccessCalls++
		return &types.Usage{}, nil
	}
	result := runConfiguredAttempt(t, attempt)

	// 全部 Key 都被信封判失败：Handled=false（可 failover 到其他渠道），且
	// HandleSuccess 从未被调用（错误没有被当成功消费）。
	require.False(t, result.Handled, "2xx 错误信封不应判为 Handled")
	require.False(t, handleSuccessCalls != 0, "HandleSuccess 被调用 %d 次，错误信封不应交给成功路径", handleSuccessCalls)
	require.False(t, result.FailoverError == nil, "应携带 FailoverError 供外层继续选渠道")
}

func TestImagesPrefix_DisconnectAtLimitPreservesReadError(t *testing.T) {
	data := strings.Repeat("A", maxImagesEnvelopeSniffBytes+1)
	body := iotest.DataErrReader(io.MultiReader(strings.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF)))
	response := &http.Response{Body: io.NopCloser(body)}
	_, complete, err := readImagesErrorEnvelopePrefix(response)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.False(t, complete)
}

func TestReadImagesErrorEnvelopePrefixRestoresLargeBody(t *testing.T) {
	original := strings.Repeat("A", maxImagesEnvelopeSniffBytes+4096)
	response := &http.Response{Body: io.NopCloser(strings.NewReader(original))}

	prefix, complete, err := readImagesErrorEnvelopePrefix(response)
	require.False(t, err != nil || complete || len(prefix) != 0, "超出探测预算时应恢复流而不缓存正文: complete=%v prefix=%d err=%v", complete, len(prefix), err)
	restored, err := io.ReadAll(response.Body)
	require.NoError(t, err, "读取恢复后的正文失败: %v", err)
	require.False(t, string(restored) != original, "恢复后的正文不完整: got=%d want=%d", len(restored), len(original))
}

func TestRectifyThinking_NoRetryOnOverrideOrShiftedMessage(t *testing.T) {
	body := []byte(`{"thinking":{"type":"enabled","budget_tokens":512},"max_tokens":8192}`)
	rejection := []byte(`{"error":{"message":"thinking.budget_tokens must be >= 1024"}}`)
	for _, key := range []string{"max_tokens", "thinking", "thinking.type", "thinking.budget_tokens"} {
		got, operation, err := rectifyThinking(body, rejection, map[string]string{key: "1024"}, nil)
		require.NoError(t, err)
		require.Empty(t, operation)
		require.Equal(t, body, got)
	}
	body = []byte(`{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"first"},{"type":"text","text":"done"}]},{"role":"user","content":"next"}]}`)
	rejection = []byte(`{"error":{"message":"messages.0.content.0.signature: Field required"}}`)
	sent, err := http.NewRequest(http.MethodPost, "https://example.com", strings.NewReader(strings.Replace(string(body), "first", "other", 1)))
	require.NoError(t, err)
	got, operation, err := rectifyThinking(body, rejection, nil, sent)
	require.NoError(t, err)
	require.Empty(t, operation)
	require.Equal(t, body, got)
}

func TestUpstreamAttemptThinkingBudgetRectifierRetriesSuccessfully(t *testing.T) {
	testUpstreamAttemptRepair(t, "claude-3-7-sonnet-20250219",
		`{"model":"claude-3-7-sonnet-20250219","thinking":{"type":"enabled","budget_tokens":500},"max_tokens":8192}`,
		`{"error":{"type":"invalid_request_error","message":"thinking.budget_tokens: Input should be greater than or equal to 1024"}}`,
		`{"id":"msg_ok","content":[{"type":"text","text":"budget ok"}]}`, []string{`"budget_tokens":1024`, `"max_tokens":8192`}, nil, false)
}

func TestUpstreamAttemptThinkingSignatureRectifierRetriesSuccessfully(t *testing.T) {
	testUpstreamAttemptRepair(t, "claude-3-7-sonnet-20250219",
		`{"model":"claude-3-7-sonnet-20250219","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"text","signature":"bad_signature"},{"type":"text","text":"hi"}]},{"role":"user","content":"next"}]}`,
		`{"error":{"message":"messages.0.content.0: Invalid 'signature' in 'thinking' block"}}`,
		`{"id":"msg_sig_ok","content":[{"type":"text","text":"signature rectified"}]}`, nil, []string{`"bad_signature"`}, false)
}

func TestUpstreamAttemptMediaSanitizerRetriesSuccessfully(t *testing.T) {
	testUpstreamAttemptRepair(t, "deepseek-chat",
		`{"model":"deepseek-chat","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"xyz"}},{"type":"text","text":"hi"}]}]}`,
		`{"error":{"message":"Model only support text input"}}`,
		`{"id":"msg_media_ok","content":[{"type":"text","text":"sanitized ok"}]}`, []string{"[Unsupported Image]"}, []string{`"base64"`}, true)
}

func testUpstreamAttemptRepair(t *testing.T, model, initialBody, rejection, success string, required, forbidden []string, vision bool) {
	t.Helper()
	var requestCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		reqBody, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if requestCount == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, rejection)
			return
		}
		for _, fragment := range required {
			assert.Contains(t, string(reqBody), fragment, "重试请求缺少修复后的字段")
		}
		for _, fragment := range forbidden {
			assert.NotContains(t, string(reqBody), fragment, "重试请求仍包含不兼容字段")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, success)
	}))
	defer server.Close()

	env := newHealthAttemptEnv(t)

	upstream := &config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{BaseURL: server.URL, APIKeys: []string{"key-a"}},
		UpstreamVision:   config.UpstreamVision{VisionCapable: vision},
	}
	upstream.ServiceType = "claude"
	attempt := newTestUpstreamAttempt(env, upstream)
	attempt.RequestedModel = model
	attempt.RequestBody = []byte(initialBody)
	attempt.NextAPIKey = func(up *config.UpstreamConfig, _ map[string]bool) (string, error) {
		return up.APIKeys[0], nil
	}
	attempt.BuildRequest = func(c *ProxyContext, _ *config.UpstreamConfig, _ string) (*http.Request, error) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			return nil, err
		}
		return http.NewRequest(http.MethodPost, server.URL, bytes.NewReader(body))
	}
	attempt.HandleSuccess = func(_ *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, _ string) (*types.Usage, error) {
		return &types.Usage{}, nil
	}
	result := runConfiguredAttempt(t, attempt)
	require.True(t, result.Handled, "整流就地重试失败: %v", result.LastError)
	require.Equal(t, "key-a", result.SuccessKey)
	require.Equal(t, 2, requestCount)
}

func TestUpstreamAttemptBreaksURLOnTransportError(t *testing.T) {
	closedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedServer.URL
	closedServer.Close()

	goodServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_ok","content":[{"type":"text","text":"ok"}]}`))
	}))
	defer goodServer.Close()

	env := newHealthAttemptEnv(t)

	upstream := &config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{
			BaseURL:  closedURL,
			BaseURLs: []string{closedURL, goodServer.URL},
			APIKeys:  []string{"key-1", "key-2"},
		},
	}

	attemptsByURL := make(map[string]int)
	attempt := newTestUpstreamAttempt(env, upstream)
	attempt.RequestedModel = "claude-3-7-sonnet-20250219"
	attempt.RequestBody = []byte(`{"model":"claude-3-7-sonnet-20250219","messages":[{"role":"user","content":"hi"}]}`)
	attempt.NextAPIKey = func(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
		attemptsByURL[up.BaseURL]++
		for _, k := range up.APIKeys {
			if !failedKeys[k] {
				return k, nil
			}
		}
		return "", errors.New("no key available")
	}
	attempt.BuildRequest = func(c *ProxyContext, up *config.UpstreamConfig, apiKey string) (*http.Request, error) {
		return http.NewRequest(http.MethodPost, up.BaseURL, strings.NewReader(`{}`))
	}
	attempt.HandleSuccess = func(_ *ProxyContext, resp *http.Response, _ *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
		return &types.Usage{}, nil
	}
	result := runConfiguredAttempt(t, attempt)

	require.Falsef(t, !result.Handled || result.SuccessKey != "key-1", "期望在第二个 BaseURL 使用 key-1 成功，实际: Handled=%v SuccessKey=%q LastError=%v", result.Handled, result.SuccessKey, result.LastError)
	require.False(t, attemptsByURL[closedURL] != 1, "传输层错误应立即跳过 BaseURL 剩余 Key，期望 1 次尝试，实际: %d", attemptsByURL[closedURL])
	require.False(t, attemptsByURL[goodServer.URL] != 1, "第二个 BaseURL 期望 1 次尝试，实际: %d", attemptsByURL[goodServer.URL])
}
