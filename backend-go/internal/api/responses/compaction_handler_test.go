package responses

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/channels"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestResponsesCompaction_DelegatesAndReplaysAfterRestart(t *testing.T) {
	for _, mode := range []string{"compact", "trigger-json", "trigger-sse"} {
		t.Run(mode, func(t *testing.T) {
			var mainCalls, summaryCalls atomic.Int64
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := mainCalls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("读取主请求失败: %v", err)
				}
				if call > 1 {
					input := string(body)
					if r.URL.Path != "/v1/responses" || !strings.Contains(input, "交接摘要") ||
						strings.Contains(input, "压缩前原文") || strings.Contains(input, respitems.ProxyCompactionPrefix) ||
						gjson.GetBytes(body, "previous_response_id").Exists() {
						t.Errorf("续聊未使用展开后的摘要: path=%s body=%s", r.URL.Path, body)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"main-%d","model":"main","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"主模型回复"}]}],"usage":{"input_tokens":11,"output_tokens":7}}`, call)
			}))
			defer main.Close()
			summary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				summaryCalls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != "/v1/chat/completions" ||
					gjson.GetBytes(body, "model").String() != "small" || gjson.GetBytes(body, "stream").Bool() ||
					!strings.Contains(string(body), "压缩前原文") || gjson.GetBytes(body, "tools").Exists() {
					t.Errorf("摘要请求未正确转换: path=%s body=%s err=%v", r.URL.Path, body, err)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"id":"summary","model":"small","choices":[{"index":0,"message":{"role":"assistant","content":"交接摘要"},"finish_reason":"stop"}],"usage":{"prompt_tokens":13,"completion_tokens":4,"total_tokens":17}}`)
			}))
			defer summary.Close()
			path := filepath.Join(t.TempDir(), "dialogue.db")
			fixture := newHistoryRouteFixture(t, path, main.URL, "main-key")
			_, err := fixture.config.UpdateChannel("responses", 0, config.UpstreamUpdate{Compaction: &config.CompactionConfig{SummaryPool: true}})
			require.NoError(t, err)
			_, err = fixture.config.AddChannel("messages", config.UpstreamConfig{
				Name: "摘要", BaseURL: summary.URL, ServiceType: "openai", APIKeys: []string{"small-key"},
				ExcludeFromConversation: true, Compaction: config.CompactionConfig{SummaryCapable: true, SummaryModel: "small"},
			})
			require.NoError(t, err)
			first := sendHistoryRequest(fixture.router, `{"model":"main","input":"压缩前原文"}`)
			require.Equal(t, http.StatusOK, first.Code, first.Body.String())
			var conversationID string
			require.NoError(t, fixture.db.QueryRow(`SELECT conversation_id FROM response_sessions WHERE last_response_id='main-1'`).Scan(&conversationID))
			before, err := fixture.registry.Lookup(context.Background(), conversationID)
			require.NoError(t, err)
			body := `{"model":"main","previous_response_id":"main-1"}`
			endpoint := "/v1/responses/compact"
			if mode != "compact" {
				endpoint = "/v1/responses"
				body = fmt.Sprintf(`{"model":"main","previous_response_id":"main-1","stream":%t,"input":[{"type":"compaction_trigger"}]}`, mode == "trigger-sse")
			}
			request := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
			request.Header.Set("X-Api-Key", "test-access")
			result := httptest.NewRecorder()
			fixture.router.ServeHTTP(result, request)
			require.Equal(t, http.StatusOK, result.Code, result.Body.String())
			require.Equal(t, "summary_pool", result.Header().Get("X-Api-Proxy-Compaction-Route"))
			require.Equal(t, int64(1), mainCalls.Load())
			require.Equal(t, int64(1), summaryCalls.Load())
			wire := result.Body.String()
			if mode == "trigger-sse" {
				for _, line := range strings.Split(wire, "\n") {
					if strings.HasPrefix(line, "data: ") && gjson.Get(strings.TrimPrefix(line, "data: "), "type").String() == "response.completed" {
						wire = gjson.Get(strings.TrimPrefix(line, "data: "), "response").Raw
						break
					}
				}
			}
			id := gjson.Get(wire, "id").String()
			require.True(t, strings.HasPrefix(id, respitems.ProxyCompactionIDPrefix), wire)
			require.Equal(t, int64(4), gjson.Get(wire, "usage.output_tokens").Int())
			output := gjson.Get(wire, "output").Array()
			require.Len(t, output, 1)
			require.Equal(t, "compaction", output[0].Get("type").String())
			after, err := fixture.registry.Lookup(context.Background(), conversationID)
			require.NoError(t, err)
			require.Equal(t, before.RequestCount, after.RequestCount)
			require.Equal(t, before.LastResolvedModel, after.LastResolvedModel)
			_, err = fixture.manager.ResolveCompaction(context.Background(), id, "different-access-key")
			require.ErrorContains(t, err, "不属于")
			fixture.close()
			fixture = newHistoryRouteFixture(t, path, main.URL, "main-key")
			for _, replay := range []string{
				fmt.Sprintf(`{"model":"main","input":[%s,{"type":"message","role":"user","content":"继续"}]}`, output[0].Raw),
				fmt.Sprintf(`{"model":"main","previous_response_id":%q,"input":"另一分支继续"}`, id),
			} {
				response := sendHistoryRequest(fixture.router, replay)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				var owner string
				require.NoError(t, fixture.db.QueryRow(`SELECT conversation_id FROM response_sessions WHERE last_response_id=?`, gjson.Get(response.Body.String(), "id").String()).Scan(&owner))
				require.Equal(t, conversationID, owner)
			}
			_, err = fixture.db.Exec(`UPDATE response_session_access SET last_access_at=? WHERE session_id IN (SELECT session_id FROM response_compactions WHERE id=?)`, time.Now().Add(-2*time.Hour).Unix(), id)
			require.NoError(t, err)
			_, err = fixture.manager.ResolveCompaction(context.Background(), id, compactionScope(&config.EnvConfig{ProxyAccessKey: "test-access"}))
			require.ErrorContains(t, err, "已过期")
			require.NoError(t, fixture.registry.DeleteWithHistory(context.Background(), conversationID, fixture.manager))
			response := sendHistoryRequest(fixture.router, fmt.Sprintf(`{"model":"main","previous_response_id":%q,"input":"继续"}`, id))
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "INVALID_COMPACTION_REFERENCE")
			require.Equal(t, int64(3), mainCalls.Load())
		})
	}
}

func TestResponsesCompaction_FailurePreservesHistory(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		emptyPool      bool
		failCommit     bool
	}{
		{name: "摘要池为空", emptyPool: true},
		{name: "摘要为空", response: `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`},
		{name: "摘要截断", response: `{"choices":[{"message":{"role":"assistant","content":"半截摘要"},"finish_reason":"length"}]}`},
		{name: "存储失败", response: `{"choices":[{"message":{"role":"assistant","content":"有效摘要"},"finish_reason":"stop"}]}`, failCommit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mainCalls atomic.Int64
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mainCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"id":"original","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"原回复"}]}]}`)
			}))
			defer main.Close()
			summary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.response)
			}))
			defer summary.Close()
			fixture := newHistoryRouteFixture(t, filepath.Join(t.TempDir(), "dialogue.db"), main.URL, "main-key")
			_, err := fixture.config.UpdateChannel("responses", 0, config.UpstreamUpdate{Compaction: &config.CompactionConfig{SummaryPool: true}})
			require.NoError(t, err)
			if !tc.emptyPool {
				_, err = fixture.config.AddChannel("messages", config.UpstreamConfig{
					Name: "摘要", BaseURL: summary.URL, ServiceType: "openai", APIKeys: []string{"summary-key"},
					ExcludeFromConversation: true, Compaction: config.CompactionConfig{SummaryCapable: true, SummaryModel: "small"},
				})
				require.NoError(t, err)
			}
			first := sendHistoryRequest(fixture.router, `{"model":"main","input":"必须保留的原文"}`)
			require.Equal(t, http.StatusOK, first.Code, first.Body.String())
			var before string
			require.NoError(t, fixture.db.QueryRow(`SELECT messages_json FROM response_sessions WHERE last_response_id='original'`).Scan(&before))
			if tc.failCommit {
				_, err = fixture.db.Exec(`CREATE TRIGGER reject_compaction BEFORE INSERT ON response_compactions BEGIN SELECT RAISE(ABORT, '模拟摘要存储失败'); END`)
				require.NoError(t, err)
			}
			response := sendHistoryRequest(fixture.router, `{"model":"main","previous_response_id":"original","input":[{"type":"compaction_trigger"}]}`)
			if tc.failCommit {
				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "保存压缩摘要失败")
			} else {
				require.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "COMPACTION_UNAVAILABLE")
			}
			var after string
			require.NoError(t, fixture.db.QueryRow(`SELECT messages_json FROM response_sessions WHERE last_response_id='original'`).Scan(&after))
			require.Equal(t, before, after)
			var count int
			require.NoError(t, fixture.db.QueryRow(`SELECT COUNT(*) FROM response_compactions`).Scan(&count))
			require.Zero(t, count)
			require.Equal(t, int64(1), mainCalls.Load())
		})
	}
}

func TestCodexCheckpoint_UsesCrossProtocolSummaryAndDashboard(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("本地文本压缩不应访问 grok 主渠道")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer main.Close()
	summary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/v1/chat/completions" || gjson.GetBytes(body, "model").String() != "deepseek-flash" || !gjson.GetBytes(body, "stream").Bool() {
			t.Errorf("摘要目标不符：path=%s body=%s err=%v", r.URL.Path, body, err)
		}
		messages := gjson.GetBytes(body, "messages").Array()
		if len(messages) != 2 || messages[0].Get("role").String() != "system" || messages[1].Get("role").String() != "user" ||
			!strings.Contains(messages[1].Get("content").String(), "检查已完成") || gjson.GetBytes(body, "tools").Exists() {
			t.Errorf("历史没有按独立文本交付：%s", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"id":"brief","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"交接摘要"},"finish_reason":null}]}

data: {"id":"brief","object":"chat.completion.chunk","model":"deepseek-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}

data: [DONE]

`)
	}))
	defer summary.Close()
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	_, err = cfg.AddChannel("responses", config.UpstreamConfig{
		Name: "grok", BaseURL: main.URL, ServiceType: "responses", APIKeys: []string{"main"},
		Compaction: config.CompactionConfig{SummaryPool: true, DetectClientPrompts: true},
	})
	require.NoError(t, err)
	_, err = cfg.AddChannel("messages", config.UpstreamConfig{
		ID: "small", Name: "商汤", BaseURL: summary.URL, ServiceType: "openai", APIKeys: []string{"small"},
		ExcludeFromConversation: true, Compaction: config.CompactionConfig{SummaryCapable: true, SummaryModel: "deepseek-flash"},
	})
	require.NoError(t, err)
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "history.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages: metrics.NewMetricsManager(), scheduler.ChannelKindResponses: metrics.NewMetricsManager(),
	}, session.NewTraceAffinityManager(), nil)
	t.Cleanup(sch.Stop)
	router := gin.New()
	router.POST("/v1/responses", Handler(&config.EnvConfig{ProxyAccessKey: "test-access", RequestTimeout: 5000, ResponseHeaderTimeout: 5, StreamIdleTimeout: 5, MaxRequestBodySize: 1 << 20}, cfg, manager, sch))
	router.GET("/dashboard", channels.GetChannelDashboard(cfg, sch, scheduler.ChannelKindResponses))

	prompt := `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.`
	last, err := json.Marshal(prompt)
	require.NoError(t, err)
	response := sendHistoryRequest(router, `{"model":"grok","stream":true,"instructions":"You are Codex.","tools":[],"tool_choice":"auto","input":[
		{"role":"user","content":"检查项目"},
		{"type":"function_call","call_id":"call-1","name":"read","arguments":"{}"},
		{"type":"function_call_output","call_id":"call-1","output":"检查已完成"},
		{"type":"message","role":"user","content":[{"type":"input_text","text":`+string(last)+`}]}
	]}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "summary_pool", response.Header().Get("X-Api-Proxy-Compaction-Route"))
	require.Contains(t, response.Body.String(), "交接摘要")
	require.Contains(t, response.Body.String(), "response.completed")
	dashboard := httptest.NewRecorder()
	router.ServeHTTP(dashboard, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	require.Equal(t, http.StatusOK, dashboard.Code, dashboard.Body.String())
	require.Positive(t, gjson.Get(dashboard.Body.String(), "otherPoolActivity.small.rpm").Float())
	require.Zero(t, gjson.Get(dashboard.Body.String(), "recentActivity.0.rpm").Float())
}

func TestCompactHandlerProtectsNativeModelAndOpaqueOutput(t *testing.T) {
	for _, tc := range []struct {
		name, model, response string
		crossChannel          bool
		status, calls         int
	}{
		{"已确认模型对", "main", `{"id":"compact-new","output":[{"type":"message","role":"user","content":"保留前缀"},{"type":"compaction","encrypted_content":"opaque"}]}`, false, 200, 1},
		{"未确认模型对", "other", ``, false, 409, 0},
		{"禁止跨渠道映射", "main", ``, true, 409, 0},
		{"无会话存储也拒绝坏密文", "main", `{"id":"compact-new","output":[{"type":"compaction","encrypted_content":null}]}`, false, 500, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || gjson.GetBytes(body, "model").String() != "cheap" || r.URL.Path != "/v1/responses/compact" || r.Header.Get("X-Api-Proxy-Task") != "" {
					t.Errorf("原生压缩发送错误: path=%s model=%s task=%s err=%v", r.URL.Path, gjson.GetBytes(body, "model").String(), r.Header.Get("X-Api-Proxy-Task"), err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.response)
			}))
			t.Cleanup(server.Close)
			cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cfg.Close()) })
			_, err = cfg.AddChannel("responses", config.UpstreamConfig{
				ID: "source", Name: "主渠道", BaseURL: server.URL, APIKeys: []string{"key"}, ServiceType: "responses",
				Compaction: config.CompactionConfig{NativeSourceModel: "main", NativeModel: "cheap", NativeCompatibilityConfirmed: true},
			})
			require.NoError(t, err)
			if tc.crossChannel {
				_, err = cfg.AddChannel("responses", config.UpstreamConfig{ID: "other", Name: "其他渠道", BaseURL: server.URL, APIKeys: []string{"other-key"}, ServiceType: "responses"})
				require.NoError(t, err)
				_, err = cfg.UpdateChannel("responses", 0, config.UpstreamUpdate{
					ModelMapping: map[string][]string{"main": {"cheap"}}, ModelMappingChannels: map[string]map[string]string{"main": {"cheap": "other"}},
				})
				require.NoError(t, err)
				// 新增渠道默认置顶；本用例必须让主渠道先被选择。
				require.NoError(t, cfg.ReorderChannels("responses", []int{0, 1}))
			}
			mm := metrics.NewMetricsManager()
			t.Cleanup(mm.Stop)
			sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindResponses: mm}, nil, nil)
			t.Cleanup(sch.Stop)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{"model":"`+tc.model+`","input":"历史"}`))
			c.Request.Header.Set("Authorization", "Bearer gateway-key")
			c.Request.Header.Set("X-Api-Proxy-Task", "compact")
			CompactHandler(&config.EnvConfig{ProxyAccessKey: "gateway-key", RequestTimeout: 5000, MaxRequestBodySize: 1 << 20}, cfg, nil, sch)(c)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, int64(tc.calls), calls.Load())
			require.Equal(t, "native", w.Header().Get("X-Api-Proxy-Compaction"))
			if tc.status == 200 {
				require.JSONEq(t, tc.response, w.Body.String())
				require.Equal(t, "native_model", w.Header().Get("X-Api-Proxy-Compaction-Route"))
			}
		})
	}
}
