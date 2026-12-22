package opencodev2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 模拟原生 HTTP 服务，只在临时目录登记。业务请求走正式驱动的连接和响应解析。
func mockDriver(t *testing.T, workspace string, route http.HandlerFunc) *Driver {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/info" {
			respond(t, w, serverInfo{PID: 42, Version: "2.6.6"})
			return
		}
		route(w, r)
	}))
	t.Cleanup(server.Close)
	mockRegistration(t, registration{URL: server.URL, PID: 42, ID: "test"})
	var discovery Discovery
	t.Cleanup(func() {
		if err := discovery.Close(); err != nil {
			t.Error(err)
		}
	})
	d, err := discovery.Resolve(t.Context(), func(context.Context) ([]string, error) {
		// 模拟专属和通用目录同时启用，工作区实际选用了第二个合法副本。
		return []string{filepath.Join(workspace, "dedicated", "SKILL.md"), filepath.Join(workspace, "enabled", "SKILL.md")}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func respond(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func mockSession(workspace string) sessionInfo {
	s := sessionInfo{ID: "ses_test", Location: location{workspace}, ProjectID: "project", Model: modelRef{ID: "chat", ProviderID: "example", Variant: "high"}}
	s.Time.Created, s.Time.Updated = 1, 2
	return s
}

func TestObserveAcrossPages(t *testing.T) {
	for _, mode := range []string{"正常结束", "加载目录指令", "外部补充输入", "后续接管", "缺少目标", "前一边界变化", "待回退", "归档"} {
		t.Run(mode, func(t *testing.T) {
			workspace := t.TempDir()
			d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("观察触发了写操作")
				}
				switch r.URL.Path {
				case "/api/session/ses_test":
					s := mockSession(workspace)
					if mode == "待回退" {
						s.Revert = &struct{}{}
					}
					if mode == "归档" {
						s.Time.Archived = &s.Time.Updated
					}
					respond(t, w, map[string]any{"data": s})
				case "/api/session/ses_test/inbox":
					respond(t, w, map[string]any{"data": []inboxItem{}})
				case "/api/session/ses_test/message":
					q := r.URL.Query()
					if q.Get("cursor") == "" {
						if q.Get("order") != "desc" {
							t.Error("第一页未按原生倒序读取")
						}
						items := []marker{{ID: "msg_a", Type: "idle", Outcome: "succeeded"}}
						if mode == "加载目录指令" {
							items = append(items, mockInstruction(t, "msg_instruction_frontend"))
						}
						if mode == "外部补充输入" {
							items = append(items, marker{ID: "msg_external", Type: "synthetic"})
						}
						if mode == "后续接管" {
							items = append([]marker{{ID: "msg_other_end", Type: "idle", Outcome: "failed"}, {ID: "msg_other", Type: "user"}}, items...)
						}
						respond(t, w, map[string]any{"data": items, "cursor": map[string]string{"next": "next+/="}})
						return
					}
					if q.Has("order") || q.Get("cursor") != "next+/=" {
						t.Error("分页参数未保留原生游标")
					}
					items := []marker{{ID: "msg_z", Type: "user"}, {ID: "msg_previous", Type: "idle", Outcome: "succeeded"}}
					if mode == "加载目录指令" {
						items = append([]marker{mockInstruction(t, "msg_instruction_backend")}, items...)
					}
					if mode == "缺少目标" {
						items = items[1:]
					}
					respond(t, w, map[string]any{"data": items, "cursor": map[string]any{"next": nil}})
				default:
					t.Errorf("意外请求 %s", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			d.skillPath = nil
			req := agentflow.ObserveRequest{Client: d.ID(), Workspace: workspace, SessionID: "ses_test", MessageID: "msg_z", PreviousIdle: "msg_previous", InspectOnly: true}
			if mode == "前一边界变化" {
				req.PreviousIdle = "msg_stale"
			}
			result, err := d.Observe(t.Context(), req)
			switch mode {
			case "正常结束", "加载目录指令", "后续接管", "外部补充输入", "前一边界变化":
				if err != nil || !result.Delivered || result.State != agentflow.ObserveEnded || result.EndIdle != "msg_a" || result.EndOutcome != "succeeded" {
					t.Fatalf("未正确恢复本轮结束证据 %+v，%v", result, err)
				}
			default:
				if err == nil || result.EndIdle != "" {
					t.Fatal("不完整的原生记录被当作正常结束")
				}
			}
		})
	}
}

func TestSendChecksSkillAndPreviousTurn(t *testing.T) {
	for _, mode := range []string{"正常", "覆盖", "其他输入", "等级不支持", "回执错位"} {
		t.Run(mode, func(t *testing.T) {
			workspace := t.TempDir()
			var sends atomic.Int32
			d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
				loc := location{workspace}
				switch r.Method + " " + r.URL.Path {
				case "GET /api/skill":
					path := filepath.Join(workspace, "enabled", "SKILL.md")
					if mode == "覆盖" {
						path = filepath.Join(workspace, "override", "SKILL.md")
					}
					respond(t, w, map[string]any{"location": loc, "data": []skill{{ID: "skill_test", Name: skillName, Path: path}}})
				case "GET /api/model":
					respond(t, w, map[string]any{"location": loc, "data": []any{map[string]any{
						"id": "chat", "providerID": "example", "enabled": true,
						"variants": []any{map[string]string{"id": "high"}}, "capabilities": map[string]bool{"tools": true},
					}}})
				case "GET /api/session/ses_test":
					respond(t, w, map[string]any{"data": mockSession(workspace)})
				case "GET /api/session/ses_test/message":
					items := []marker{{ID: "msg_end", Type: "idle", Outcome: "succeeded"}, {ID: "msg_first", Type: "user"}}
					if mode == "其他输入" {
						items = append([]marker{{ID: "msg_manual", Type: "user"}}, items...)
					}
					respond(t, w, map[string]any{"data": items, "cursor": map[string]any{}})
				case "GET /api/session/ses_test/inbox", "GET /api/session/ses_test/form", "GET /api/session/ses_test/permission":
					respond(t, w, map[string]any{"data": []any{}})
				case "POST /api/session/ses_test/prompt":
					sends.Add(1)
					var body struct {
						ID, Text, Delivery string
						Skills             []skill
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID != "msg_next" || body.Text != "继续" || body.Delivery != "queue" || len(body.Skills) != 1 || body.Skills[0].ID != "skill_test" {
						t.Error("派发未保留预留身份、输入或实际技能")
					}
					if mode == "回执错位" {
						body.ID = "msg_wrong"
					}
					respond(t, w, map[string]any{"data": inboxItem{ID: body.ID, SessionID: "ses_test", Type: "user", Delivery: "queue"}})
				default:
					t.Errorf("意外操作 %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			})
			req := agentflow.SendRequest{Client: d.ID(), Workspace: workspace, SessionID: "ses_test", MessageID: "msg_next", Model: "example/chat",
				ThinkingLevel: "high", PreviousIdle: "msg_end", PreviousMessageID: "msg_first", Prompt: "继续"}
			if mode == "等级不支持" {
				req.ThinkingLevel = "xhigh"
			}
			receipt, err := d.Send(t.Context(), req)
			var failure *agentflow.DriverError
			switch mode {
			case "正常", "其他输入":
				if err != nil || !receipt.Queued || sends.Load() != 1 || receipt.MessageID != req.MessageID {
					t.Fatalf("入队回执错误 %+v，%v", receipt, err)
				}
			case "回执错位":
				if !errors.As(err, &failure) || failure.Kind != agentflow.DriverUnknown || sends.Load() != 1 {
					t.Fatal("回执错位后未保留未知结果")
				}
			default:
				if !errors.As(err, &failure) || failure.Kind != agentflow.DriverRejected || sends.Load() != 0 {
					t.Fatal("未在投递前拒绝")
				}
			}
		})
	}
}

func TestRecallDoesNotMistakeDeliveryForCancellation(t *testing.T) {
	workspace := t.TempDir()
	var cancelled atomic.Bool
	d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/session/ses_test":
			respond(t, w, map[string]any{"data": mockSession(workspace)})
		case "GET /api/session/ses_test/inbox":
			queue := []inboxItem{}
			if !cancelled.Load() {
				queue = append(queue, inboxItem{SessionID: "ses_test", Type: "user", ID: "msg_target", Delivery: "queue"})
			}
			respond(t, w, map[string]any{"data": queue})
		case "DELETE /api/session/ses_test/inbox/msg_target":
			cancelled.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/session/ses_test/message/msg_target":
			respond(t, w, map[string]any{"data": marker{ID: "msg_target", Type: "user"}})
		default:
			t.Error("撤回竞态触发了其他操作")
			w.WriteHeader(404)
		}
	})
	d.skillPath = nil
	result, err := d.Interrupt(t.Context(), agentflow.InterruptRequest{Client: d.ID(), Workspace: workspace, SessionID: "ses_test",
		MessageID: "msg_target", TurnID: "turn", Revision: 1, Action: "pause"})
	var failure *agentflow.DriverError
	if !cancelled.Load() || !errors.As(err, &failure) || failure.Kind != agentflow.DriverUnknown || result.Status == agentflow.InterruptRecalled {
		t.Fatal("投递与撤回发生竞争时错误确认撤回")
	}
}
