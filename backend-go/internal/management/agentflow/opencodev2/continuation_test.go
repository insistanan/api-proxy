package opencodev2

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestSend_QueuesAnswerWhileManualConversationKeepsCurrentModel(t *testing.T) {
	workspace := t.TempDir()
	var sends, switches int
	d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/skill":
			respond(t, w, map[string]any{"location": location{workspace}, "data": []skill{
				{ID: "skill_test", Name: skillName, Path: filepath.Join(workspace, "enabled", "SKILL.md")},
			}})
		case "GET /api/model":
			respond(t, w, map[string]any{"location": location{workspace}, "data": []any{map[string]any{
				"id": "manual", "providerID": "example", "enabled": true,
				"variants": []any{map[string]string{"id": "high"}}, "capabilities": map[string]bool{"tools": true},
			}}})
		case "GET /api/session/ses_test":
			s := mockSession(workspace)
			s.Model.ID = "manual"
			now := s.Time.Updated + 1
			s.Time.Busy = &now
			respond(t, w, map[string]any{"data": s})
		case "POST /api/session/ses_test/model":
			switches++
			w.WriteHeader(204)
		case "POST /api/session/ses_test/prompt":
			sends++
			var input struct{ ID, Text, Delivery string }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			if input.Text != "允许当前模型继续" || input.Delivery != "queue" {
				t.Fatal("决策回答未按原文排队")
			}
			respond(t, w, map[string]any{"data": inboxItem{ID: input.ID, Type: "user", SessionID: "ses_test", Delivery: "queue"}})
		default:
			t.Errorf("不应以旧边界、队列或模型拦截回答：%s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	receipt, err := d.Send(t.Context(), agentflow.SendRequest{Client: d.ID(), SessionID: "ses_test", Workspace: workspace,
		MessageID: "msg_answer", Prompt: "允许当前模型继续", Model: "example/old", ThinkingLevel: "high",
		PreviousMessageID: "msg_old", PreviousIdle: "msg_old_idle", KeepModel: true})
	if err != nil || !receipt.Queued || receipt.Model != "example/manual" || sends != 1 || switches != 0 {
		t.Fatalf("回答未进入原会话或强制恢复旧模型：%+v，%v，发送/换模=%d/%d", receipt, err, sends, switches)
	}
}
