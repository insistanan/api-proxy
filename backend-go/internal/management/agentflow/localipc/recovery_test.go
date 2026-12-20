package localipc

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/opencodev2"
)

func wireJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// 两个模拟服务分别代表重启前后的原生客户端。仅使用临时状态目录和临时运行库。
func historyServer(t *testing.T, dir, workspace, mode string, pid int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("恢复期间发生原生写操作 %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var response any
		switch r.URL.Path {
		case "/api/info":
			response = map[string]any{"pid": pid, "version": "2.6.6"}
		case "/api/session/ses_test":
			stamp := map[string]int{"created": 1, "updated": 3, "busy": 2}
			if mode != "active" {
				stamp["idle"] = 3
			}
			response = map[string]any{"data": map[string]any{
				"id": "ses_test", "projectID": "project", "location": map[string]string{"directory": workspace}, "time": stamp,
				"model": map[string]string{"providerID": "example", "id": "chat", "variant": "high"},
			}}
		case "/api/session/ses_test/inbox", "/api/session/ses_test/permission", "/api/session/ses_test/form":
			response = map[string]any{"data": []any{}}
		case "/api/session/ses_test/message":
			var messages []map[string]string
			if mode != "active" && mode != "missing-idle" {
				messages = append(messages, map[string]string{"id": "msg_end", "type": "idle", "outcome": "succeeded"})
			}
			if mode != "missing-input" {
				messages = append(messages, map[string]string{"id": "msg_target", "type": "user"})
			}
			messages = append(messages, map[string]string{"id": "msg_previous", "type": "idle", "outcome": "succeeded"})
			response = map[string]any{"data": messages, "cursor": map[string]any{"next": nil}}
		default:
			t.Errorf("意外的原生读取 %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(response); err != nil && r.Context().Err() == nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	reg := wireJSON(t, map[string]any{"pid": pid, "url": server.URL, "version": "2.6.6"})
	if err := os.WriteFile(filepath.Join(dir, "service.json"), reg, 0600); err != nil {
		t.Fatal(err)
	}
	return server
}

func awaitRecovery(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !check() {
		select {
		case <-deadline.C:
			t.Fatal("未等到调度器提交预期状态")
		case <-tick.C:
		}
	}
}

func TestOfflineFeedbackAcrossRestart(t *testing.T) {
	for _, mode := range []string{"ended", "missing-input", "missing-idle"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			root, workspace := t.TempDir(), t.TempDir()
			t.Setenv("XDG_STATE_HOME", root)
			dir := filepath.Join(root, "opencode")
			if err := privateDir(dir); err != nil {
				t.Fatal(err)
			}
			first := historyServer(t, dir, workspace, "active", 41)
			var discovery opencodev2.Discovery
			t.Cleanup(func() {
				if err := discovery.Close(); err != nil {
					t.Error(err)
				}
			})
			resolve := func(ctx context.Context, client string) (agentflow.AgentDriver, error) {
				if client != "opencode" {
					return nil, agentflow.ErrInvalid
				}
				return discovery.Resolve(ctx, nil, nil)
			}
			driver, err := resolve(ctx, "opencode")
			if err != nil {
				t.Fatal(err)
			}
			binding := Binding{Client: driver.ID(), SessionID: "ses_test", Workspace: workspace}
			const plan = `{"version":1,"sessions":["B"],"tasks":[{"id":"first","session":"origin","input":"分析","model":"example/chat","thinkingLevel":"high","needs":[]},{"id":"next","session":"B","input":"复核","model":"example/chat","thinkingLevel":"high","needs":["first"]}]}`
			// 模拟已由当前输入读取方核验的首轮，恢复阶段不得再次登记。
			source := func(context.Context, Binding) (agentflow.LocalSource, error) {
				return agentflow.LocalSource{Client: driver.ID(), Scope: driver.Scope(), Workspace: workspace,
					SessionID: binding.SessionID, MessageID: "msg_target", PreviousIdle: "msg_previous",
					Prompt: "@agent-orchestration " + plan, Model: "example/chat", ThinkingLevel: "high",
					Capabilities: agentflow.InstalledAgent{Models: []agentflow.AgentModelOption{{ID: "example/chat", ThinkingLevels: []string{"high"}}}},
				}, nil
			}
			open := func() (*agentflow.Store, *Gateway) {
				t.Helper()
				s, err := agentflow.Open(ctx, filepath.Join(root, "runtime.db"))
				if err != nil {
					t.Fatal(err)
				}
				g, err := openGateway(root, s, source)
				if err != nil {
					t.Fatal(errors.Join(err, s.Close()))
				}
				return s, g
			}
			gate := func(context.Context, string) error { return nil }
			var receipt agentflow.LocalReceipt
			func() {
				s, g := open()
				stop := s.StartScheduler(ctx, resolve, gate)
				defer func() {
					if err := errors.Join(stop(), s.Close()); err != nil {
						t.Error(err)
					}
				}()
				connect := wireJSON(t, envelope{Version: agentflow.LocalProtocol, Action: "connect", Body: wireJSON(t, map[string]any{
					"id": rand.Text(), "title": "恢复对账", "plan": json.RawMessage(plan),
				})})
				awaitRecovery(t, func() bool {
					var err error
					receipt, err = g.Handle(ctx, binding, connect)
					if errors.Is(err, agentflow.ErrRecovering) {
						return false
					}
					if err != nil {
						t.Fatal(err)
					}
					return true
				})
			}()
			first.Close()
			historyServer(t, dir, workspace, mode, 42)
			source = func(context.Context, Binding) (agentflow.LocalSource, error) {
				t.Error("离线反馈触发了重新登记")
				return agentflow.LocalSource{}, agentflow.ErrInvalid
			}
			s, g := open()
			defer s.Close()
			event := rand.Text()
			path := filepath.Join(root, "pending", event+".json")
			stage := func(b Binding, text string) {
				t.Helper()
				body := wireJSON(t, map[string]string{"runId": receipt.RunID, "turn": receipt.Turn, "eventId": event, "text": text})
				raw := wireJSON(t, request{Binding: b, Request: wireJSON(t, envelope{Version: agentflow.LocalProtocol, Action: "finish", Body: body})})
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			stage(binding, "离线交付")
			if err := g.Drain(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("调度器就绪前丢失了离线交付")
			}
			stop := s.StartScheduler(ctx, resolve, gate)
			defer stop()
			read := func() agentflow.Run {
				t.Helper()
				detail, err := s.GetRun(ctx, receipt.RunID)
				if err != nil {
					t.Fatal(err)
				}
				return detail.Run
			}
			awaitRecovery(t, func() bool {
				if err := g.Drain(ctx); err != nil {
					t.Fatal(err)
				}
				step := read().Execution.Steps[0]
				return step.Delivery == "离线交付" && (step.Phase == agentflow.TurnEnded || step.Phase == agentflow.TurnUnknown)
			})
			before := read()
			// 模拟数据库已提交、私有回执未能保留。只读核对不能依赖原生输入仍然活跃。
			receiptPath := filepath.Join(root, "receipts", receipt.Turn+".json")
			if err := os.Remove(receiptPath); err != nil {
				t.Fatal(err)
			}
			lookup := wireJSON(t, envelope{Version: agentflow.LocalProtocol, Action: "connect", Lookup: true,
				Body: wireJSON(t, map[string]any{"id": receipt.RequestID, "title": "恢复对账", "plan": json.RawMessage(plan)})})
			other := binding
			other.Workspace = t.TempDir()
			if _, err := g.Handle(ctx, other, lookup); !errors.Is(err, agentflow.ErrConflict) {
				t.Fatalf("工作区不一致仍返回原回执，%v", err)
			}
			if got, err := g.Handle(ctx, binding, lookup); err != nil || got != receipt {
				t.Fatalf("重启后无法从原登记恢复回执，%+v，%v", got, err)
			}
			variant := binding
			variant.Workspace = filepath.ToSlash(binding.Workspace) + "/"
			if got, err := g.Handle(ctx, variant, lookup); err != nil || got != receipt {
				t.Fatalf("等价工作区路径无法恢复回执，%+v，%v", got, err)
			}
			if stored, err := g.registered(variant, receipt.RunID, receipt.Turn); err != nil || stored.MessageID != "msg_target" {
				t.Fatalf("未恢复原消息的本机回执，%v", err)
			}
			step := before.Execution.Steps[0]
			if !step.Sent || (step.Status == agentflow.RunStatusCompleted) != (mode == "ended") ||
				before.Execution.Control != "hold" || before.Execution.Steps[1].Turn != "" {
				t.Fatalf("重启对账错误，首项状态 %s，控制 %s", step.Status, before.Execution.Control)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("已提交的暂存文件未清理")
			}
			wrong := binding
			wrong.SessionID = "ses_other"
			for _, item := range []struct {
				binding Binding
				text    string
				reject  int
			}{{binding, "离线交付", 0}, {binding, "冲突", 1}, {wrong, "离线交付", 2}} {
				stage(item.binding, item.text)
				if err := g.Drain(ctx); err != nil {
					t.Fatal(err)
				}
				if entries, err := os.ReadDir(filepath.Join(root, "rejected")); err != nil || len(entries) != item.reject {
					t.Fatalf("隔离文件数量错误 %d，%v", len(entries), err)
				}
				if after := read(); after.Revision != before.Revision || after.EventCount != before.EventCount {
					t.Fatal("重复或冲突反馈改变了运行")
				}
			}
		})
	}
}
