package responses

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/metrics"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type historyRouteFixture struct {
	router   *gin.Engine
	db       *sql.DB
	manager  *session.SessionManager
	registry *conversation.Registry
	metrics  *metrics.MetricsManager
	config   *config.ConfigManager
	close    func()
}

func TestResponseHistory_MissingManagerReturnsClientError(t *testing.T) {
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://unused.example", ServiceType: "responses"}}
	body := []byte(`{"model":"m","input":"next","previous_response_id":"unknown"}`)
	provider := &providers.ResponsesProvider{SessionManager: responseSessions(nil)}
	_, err := provider.BuildRequest(providers.RequestInput{Ctx: t.Context(), Body: body}, upstream, "key")
	var historyErr *providers.ResponseHistoryError
	require.ErrorAs(t, err, &historyErr)
	_, err = providers.PrepareNativeResponseHistory(t.Context(), responseSessions(nil), "", body, upstream.RequestIdentity("key").Fingerprint(), nil)
	require.ErrorAs(t, err, &historyErr)
}

func newHistoryRouteFixture(t *testing.T, path, url, key string) *historyRouteFixture {
	t.Helper()
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	registry, err := conversation.NewPersistentRegistryWithDB(db)
	require.NoError(t, err)
	manager, err := session.NewPersistentSessionManagerWithDB(db, time.Hour, 0, 0)
	require.NoError(t, err)
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	require.NoError(t, cfg.SetFuzzyModeEnabled(false))
	_, err = cfg.AddChannel("responses", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "upstream", BaseURL: url, ServiceType: "responses", APIKeys: []string{key, "reserve-key"}}})
	require.NoError(t, err)
	mm := metrics.NewMetricsManager()
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindResponses: mm,
		scheduler.ChannelKindMessages:  metrics.NewMetricsManager(),
	}, nil, nil)
	sch.SetConversationRegistry(registry)
	require.NoError(t, manager.BindRegistry(registry))
	router := gin.New()
	router.Use(common.BindProxyServices(proxycore.Services{Conversations: registry}))
	env := &config.EnvConfig{ProxyAccessKey: "test-access", RequestTimeout: 5000, ResponseHeaderTimeout: 5, MaxRequestBodySize: 10 << 20}
	router.POST("/v1/responses", Handler(env, cfg, manager, sch))
	router.POST("/v1/responses/compact", CompactHandler(env, cfg, manager, sch))
	once := &sync.Once{}
	close := func() {
		once.Do(func() {
			sch.Stop()
			manager.Stop()
			require.NoError(t, registry.Stop())
			mm.Stop()
			require.NoError(t, cfg.Close())
			require.NoError(t, db.Close())
		})
	}
	t.Cleanup(close)
	return &historyRouteFixture{router: router, db: db, manager: manager, registry: registry, metrics: mm, config: cfg, close: close}
}
func sendHistoryRequest(router http.Handler, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "test-access")
	router.ServeHTTP(recorder, req)
	return recorder
}

func TestNativeRequests_WithoutPreviousIDKeepIndependentInputRoots(t *testing.T) {
	var calls atomic.Int64
	bodies := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		bodies <- string(body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"independent-%d","model":"m","status":"completed","output":[{"type":"message","role":"assistant","content":"answer"}],"usage":{"input_tokens":1,"output_tokens":1}}`, calls.Add(1))
	}))
	defer server.Close()
	fixture := newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "history.db"), server.URL, "key")
	for _, text := range []string{"旧窗口", "客户端新窗口"} {
		body := fmt.Sprintf(`{"model":"m","conversation_id":"same-thread","input":[{"role":"user","content":%q}],"future_field":{"number":9007199254740993}}`, text)
		response := sendHistoryRequest(fixture.router, body)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, body, <-bodies, "原生请求无需改写时，应保留全部原始字段与数字")
	}
	first, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "independent-1", "")
	require.NoError(t, err)
	second, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "independent-2", "")
	require.NoError(t, err)
	require.Equal(t, first.ConversationID, second.ConversationID)
	require.NotEqual(t, first.ID, second.ID)
	require.Len(t, first.Messages, 2)
	require.Len(t, second.Messages, 2)
	require.Equal(t, "旧窗口", first.Messages[0].Content)
	require.Equal(t, "客户端新窗口", second.Messages[0].Content)
}

func TestAutomaticCompaction_ValidatesBeforeReplacingHistory(t *testing.T) {
	for _, typ := range []string{"compaction", "compaction_summary"} {
		for _, stream := range []bool{false, true} {
			for _, valid := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/valid=%t", typ, stream, valid), func(t *testing.T) {
					var calls atomic.Int64
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						call := calls.Add(1)
						output := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"旧历史"}]}]`
						if call > 1 {
							encrypted := "null"
							if valid {
								encrypted = `"opaque"`
							}
							output = fmt.Sprintf(`[{"type":%q,"encrypted_content":%s}]`, typ, encrypted)
						}
						response := fmt.Sprintf(`{"id":"response-%d","model":"m","status":"completed","output":%s,"usage":{"input_tokens":11,"output_tokens":7}}`, call, output)
						if call > 1 && stream {
							w.Header().Set("Content-Type", "text/event-stream")
							fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", response)
						} else {
							w.Header().Set("Content-Type", "application/json")
							io.WriteString(w, response)
						}
					}))
					defer server.Close()
					fixture := newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "dialogue.db"), server.URL, "key")
					response := sendHistoryRequest(fixture.router, `{"model":"m","input":"保留原始上下文"}`)
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					before, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "response-1", "")
					require.NoError(t, err)
					response = sendHistoryRequest(fixture.router, fmt.Sprintf(`{"model":"m","previous_response_id":"response-1","input":"继续","context_management":[{"type":"compaction","compact_threshold":1000}],"stream":%t}`, stream))
					require.Equal(t, int64(2), calls.Load(), response.Body.String())
					_, oldKnown, err := fixture.manager.ResponseOwner(context.Background(), "response-1")
					require.NoError(t, err)
					_, newKnown, err := fixture.manager.ResponseOwner(context.Background(), "response-2")
					require.NoError(t, err)
					require.Equal(t, !valid, oldKnown)
					require.Equal(t, valid, newKnown)
					if valid {
						require.Equal(t, http.StatusOK, response.Code, response.Body.String())
						after, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "response-2", "")
						require.NoError(t, err)
						require.Len(t, after.Messages, 1)
						require.Equal(t, "opaque", after.Messages[0].EncryptedContent)
					} else {
						require.Contains(t, response.Body.String(), "缺少有效 encrypted_content")
						require.NotContains(t, response.Body.String(), `"type":"response.completed"`)
						after, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "response-1", "")
						require.NoError(t, err)
						require.Equal(t, before.Messages, after.Messages)
						require.Equal(t, before.Version, after.Version)
					}
				})
			}
		}
	}
}

func TestImageToolHistoryRestoresAfterRestartAndCredentialChange(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, image := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/image=%t", stream, image), func(t *testing.T) {
				var calls atomic.Int64
				var secondBody []byte
				output := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"仅返回文字"}]}]`
				if image {
					output = `[{"id":"img","type":"image_generation_call","status":"completed","result":"AQID","revised_prompt":"中文图片","future":{"mode":"keep","large":9007199254740993}}]`
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					call := calls.Add(1)
					if call == 2 {
						secondBody = body
					}
					response := fmt.Sprintf(`{"id":"response-%d","object":"response","model":"m","status":"completed","output":%s,"usage":{"input_tokens":11,"output_tokens":7,"total_tokens":18}}`, call, output)
					if gjson.GetBytes(body, "stream").Bool() {
						w.Header().Set("Content-Type", "text/event-stream")
						// 两个 data 行构成一个完整 JSON 事件，覆盖 HTTP 交付入口。
						fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\ndata: \"response\":%s}\n\n", response)
					} else {
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, response)
					}
				}))
				defer server.Close()
				path := filepath.Join(t.TempDir(), "dialogue.db")
				first := newHistoryRouteFixture(t, path, server.URL, "first-key")
				response := sendHistoryRequest(first.router, fmt.Sprintf(`{"model":"m","input":[{"role":"user","content":"画图","future_input":9007199254740993}],"stream":%t,"tools":[{"type":"image_generation"}]}`, stream))
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "response-1")
				if image {
					require.Contains(t, response.Body.String(), "AQID")
				}
				first.close()
				second := newHistoryRouteFixture(t, path, server.URL, "second-key")
				response = sendHistoryRequest(second.router, `{"model":"m","previous_response_id":"response-1","input":"继续"}`)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Equal(t, int64(2), calls.Load())
				require.False(t, gjson.GetBytes(secondBody, "previous_response_id").Exists())
				require.Contains(t, string(secondBody), "画图")
				require.Equal(t, "9007199254740993", gjson.GetBytes(secondBody, "input.0.future_input").Raw)
				require.Contains(t, string(secondBody), "继续")
				if image {
					require.Contains(t, string(secondBody), "AQID")
					require.Contains(t, string(secondBody), "future")
					require.Contains(t, string(secondBody), "9007199254740993")
				} else {
					require.Contains(t, string(secondBody), "仅返回文字")
				}
			})
		}
	}
}
func TestResponsesLocalCommitFailureDoesNotRetryOrPublishTerminal(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			var calls atomic.Int64
			var fixture *historyRouteFixture
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, err := fixture.db.Exec(`CREATE TRIGGER fail_commit BEFORE UPDATE ON response_sessions BEGIN SELECT RAISE(ABORT,'injected'); END`)
				assert.False(t, err != nil, err)
				response := `{"id":"not-published","model":"m","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":11,"output_tokens":7}}`
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", response)
				} else {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, response)
				}
			}))
			defer server.Close()
			fixture = newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "dialogue.db"), server.URL, "first-key")
			response := sendHistoryRequest(fixture.router, fmt.Sprintf(`{"model":"m","input":"hello","stream":%t}`, stream))
			require.Equal(t, int64(1), calls.Load(), response.Body.String())
			require.NotContains(t, response.Body.String(), `"type":"response.completed"`)
			require.Contains(t, response.Body.String(), "保存 Responses 历史失败")
			var count int
			require.NoError(t, fixture.db.QueryRow(`SELECT COUNT(*) FROM response_session_mappings`).Scan(&count))
			require.Zero(t, count)
			_, known, err := fixture.manager.ResponseOwner(context.Background(), "not-published")
			require.NoError(t, err)
			require.False(t, known)
			for _, key := range []string{"first-key", "reserve-key"} {
				if metric := fixture.metrics.GetKeyMetrics(server.URL, key, 0); metric != nil {
					require.Zero(t, metric.FailureCount)
				}
			}
		})
	}
}

func TestIncompleteResponsesDoNotPersistPartialTools(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := `{"id":"incomplete","model":"m","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","status":"incomplete","role":"assistant","content":[{"type":"output_text","text":"已交付文字"}]},{"type":"function_call","status":"incomplete","call_id":"partial","name":"exec","arguments":"{"}],"usage":{"input_tokens":11,"output_tokens":7}}`
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"type\":\"response.incomplete\",\"response\":%s}\n\n", response)
				} else {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, response)
				}
			}))
			defer server.Close()
			fixture := newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "dialogue.db"), server.URL, "first-key")
			response := sendHistoryRequest(fixture.router, fmt.Sprintf(`{"model":"m","input":"hello","stream":%t}`, stream))
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "partial", "客户端保留上游实际截断结果")
			history, err := fixture.manager.GetOrCreateSessionForConversation(context.Background(), "incomplete", "")
			require.NoError(t, err, response.Body.String())
			require.Len(t, history.Messages, 2)
			require.Equal(t, "message", history.Messages[1].Type)
		})
	}
}

func TestHTTPTruncationDoesNotPublishRecoverableHistory(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"truncated\"}}\n\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"item_id\":\"message\",\"content_index\":0,\"delta\":\"已交付\"}\n\n"
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", fmt.Sprint(len(body)+100))
		io.WriteString(w, body)
		w.(http.Flusher).Flush()
	}))
	defer server.Close()
	fixture := newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "dialogue.db"), server.URL, "first-key")
	response := sendHistoryRequest(fixture.router, `{"model":"m","input":"hello","stream":true}`)
	require.Contains(t, response.Body.String(), "已交付")
	require.NotContains(t, response.Body.String(), `"type":"response.completed"`)
	require.Equal(t, int64(1), calls.Load())
	_, known, err := fixture.manager.ResponseOwner(context.Background(), "truncated")
	require.NoError(t, err)
	require.False(t, known)
}

func TestConcurrentResponsesStaySuccessfulAndRestoreTheirOwnBranches(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			var arrived atomic.Int64
			release := make(chan struct{})
			requests := make(chan string, 8)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				requests <- string(body)
				input := gjson.GetBytes(body, "input").String()
				if input == "A" || input == "B" {
					if arrived.Add(1) == 2 {
						close(release)
					}
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				id := input
				if gjson.GetBytes(body, "input").IsArray() {
					id = fmt.Sprint("continued-", gjson.GetBytes(body, "input.3.content.0.text").String())
				}
				response := fmt.Sprintf(`{"id":%q,"model":"m","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":10,"output_tokens":5}}`, id, "answer-"+id)
				if gjson.GetBytes(body, "stream").Bool() {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", response)
				} else {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, response)
				}
			}))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "history.db")
			first := newHistoryRouteFixture(t, path, server.URL, "first-key")
			seed := sendHistoryRequest(first.router, `{"model":"m","input":"parent"}`)
			require.Equal(t, 200, seed.Code, seed.Body.String())
			<-requests
			results := make(chan *httptest.ResponseRecorder, 2)
			for _, input := range []string{"A", "B"} {
				go func() {
					results <- sendHistoryRequest(first.router, fmt.Sprintf(`{"model":"m","previous_response_id":"parent","input":%q,"stream":%t}`, input, stream))
				}()
			}
			for range 2 {
				response := <-results
				require.Equal(t, 200, response.Code, response.Body.String())
				require.NotContains(t, response.Body.String(), "保存 Responses 历史失败")
				require.Contains(t, response.Body.String(), `"status":"completed"`)
				<-requests
			}
			require.Equal(t, int64(2), arrived.Load())
			first.close()
			second := newHistoryRouteFixture(t, path, server.URL, "new-key")
			for _, id := range []string{"A", "B"} {
				response := sendHistoryRequest(second.router, fmt.Sprintf(`{"model":"m","previous_response_id":%q,"input":"继续"}`, id))
				require.Equal(t, 200, response.Code, response.Body.String())
				body := <-requests
				require.Contains(t, body, "answer-parent")
				require.Contains(t, body, "answer-"+id)
				other := map[string]string{"A": "B", "B": "A"}[id]
				require.NotContains(t, body, "answer-"+other)
			}
		})
	}
}
