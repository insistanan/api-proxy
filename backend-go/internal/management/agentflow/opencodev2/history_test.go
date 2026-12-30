package opencodev2

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestHistory_NativeCursorAndVerifiedEnd(t *testing.T) {
	ws := t.TempDir()
	d := mockDriver(t, ws, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("只读请求触发写入")
		}
		switch r.URL.Path {
		case "/api/session/ses_test":
			respond(t, w, map[string]any{"data": mockSession(ws)})
		case "/api/session/ses_test/message/msg_z":
			respond(t, w, map[string]any{"data": map[string]string{"type": "user", "id": "msg_z", "text": "原话"}})
		case "/api/session/ses_test/message":
			if r.URL.Query().Get("cursor") == "" {
				if r.URL.Query().Get("order") != "desc" {
					t.Error("不是原生倒序")
				}
				respond(t, w, map[string]any{"data": []any{
					map[string]string{"id": "msg_new", "type": "user", "text": "交接后补充"},
					marker{ID: "msg_a", Type: "idle", Outcome: "succeeded"},
					map[string]any{"id": "msg_b", "type": "assistant", "parts": []any{map[string]string{"type": "text", "text": "实施依据"}, map[string]string{"type": "reasoning", "text": "隐私"}, map[string]string{"type": "tool", "text": "工具"}}},
				}, "cursor": map[string]string{"next": "native+/="}})
				return
			}
			if r.URL.Query().Has("order") || r.URL.Query().Get("cursor") != "native+/=" {
				t.Error("游标错位")
			}
			respond(t, w, map[string]any{"data": []any{
				map[string]string{"type": "user", "id": "msg_apxf_task", "text": "内部任务"},
				map[string]string{"type": "user", "id": "msg_z"},
				map[string]string{"type": "skill", "id": "msg_skill", "text": "技能"},
				map[string]string{"type": "system", "id": "msg_s", "text": "系统"},
				map[string]any{"type": "assistant", "id": "msg_c", "content": []any{map[string]string{"type": "text", "text": "旧答复"}, map[string]string{"type": "reasoning", "text": "推理"}}},
				map[string]string{"type": "user", "id": "msg_d", "text": "Authorization: private-test"},
			}, "cursor": map[string]any{}})
		default:
			t.Errorf("意外请求 %s", r.URL.Path)
		}
	})
	b := agentflow.HistoryBoundary{Workspace: ws, SessionID: "ses_test", MessageID: "msg_z"}
	var text strings.Builder
	visit := func(_, s string) bool { text.WriteString(s); return true }
	if err := d.ReadHistory(t.Context(), b, visit); err != nil || text.String() != "原话旧答复[已隐藏含敏感字段的消息]" {
		t.Fatalf("错误的可见范围：%q %v", text.String(), err)
	}
	b.MessageID, b.EndIdle = "msg_apxf_task", "msg_a"
	text.Reset()
	if err := d.ReadHistory(t.Context(), b, visit); err != nil || text.String() != "实施依据" {
		t.Fatalf("反向核对：%q %v", text.String(), err)
	}
	b.MessageID = "msg_z"
	if err := d.ReadHistory(t.Context(), b, visit); !errors.Is(err, errAmbiguous) {
		t.Fatal("跨轮结束未拒绝")
	}
	b.MessageID, b.EndIdle = "msg_deleted", ""
	if err := d.ReadHistory(t.Context(), b, visit); !errors.Is(err, agentflow.ErrConflict) {
		t.Fatal("缺失边界未拒绝")
	}
	b.Workspace = t.TempDir()
	if err := d.ReadHistory(t.Context(), b, visit); !errors.Is(err, errUnavailable) {
		t.Fatal("跨工作区未拒绝")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.ReadHistory(ctx, b, visit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestHistory_RefusesAmbiguityAndCompaction(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		items []marker
		want  error
	}{
		{"重复", []marker{{ID: "msg_cut", Type: "user"}, {ID: "msg_cut", Type: "user"}}, errAmbiguous},
		{"压缩", []marker{{ID: "msg_summary", Type: "compaction"}}, errCompacted},
		{"换目录", []marker{{ID: "msg_loc", Type: "location-switched"}, {ID: "msg_cut", Type: "user"}}, errAmbiguous},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			ws := t.TempDir()
			d := mockDriver(t, ws, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/session/ses_test" {
					respond(t, w, map[string]any{"data": mockSession(ws)})
					return
				}
				respond(t, w, map[string]any{"data": tc.items, "cursor": map[string]any{}})
			})
			err := d.ReadHistory(t.Context(), agentflow.HistoryBoundary{SessionID: "ses_test", Workspace: ws, MessageID: "msg_cut"}, func(string, string) bool { t.Fatal("错误返回历史"); return false })
			if !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestHistory_StreamLargePagesAndStopAtBudget(t *testing.T) {
	ws := t.TempDir()
	var pages atomic.Int32
	d := mockDriver(t, ws, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_test" {
			respond(t, w, map[string]any{"data": mockSession(ws)})
			return
		}
		pages.Add(1)
		cursor := r.URL.Query().Get("cursor")
		n := 0
		if cursor != "" {
			var err error
			n, err = strconv.Atoi(cursor)
			if err != nil {
				t.Error(err)
				return
			}
		}
		items := make([]map[string]string, 16)
		for i := range items {
			items[i] = map[string]string{"id": "msg_" + strconv.Itoa(n*16+i), "type": "user", "text": "长消息" + strings.Repeat("字", 500)}
		}
		respond(t, w, map[string]any{"data": items, "cursor": map[string]any{"next": strconv.Itoa(n + 1)}})
	})
	b := agentflow.HistoryBoundary{SessionID: "ses_test", Workspace: ws, MessageID: "msg_15"}
	seen := 0
	if err := d.ReadHistory(t.Context(), b, func(_, text string) bool { seen++; return seen < 2 }); err != nil || seen != 2 || pages.Load() != 2 {
		t.Fatalf("早停错误：%d %d %v", seen, pages.Load(), err)
	}
	pages.Store(0)
	b.MessageID = "msg_deleted"
	if err := d.ReadHistory(t.Context(), b, func(string, string) bool { t.Fatal("越界"); return false }); !errors.Is(err, errBudget) || pages.Load() != 128 {
		t.Fatalf("扫描无上限：%d %v", pages.Load(), err)
	}
}
