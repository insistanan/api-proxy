package opencodev2

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/drivertest"
)

func TestDriverContract(t *testing.T) {
	workspace := t.TempDir()
	s := mockSession(workspace)
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var creates, sends, interrupts int
	queue := []inboxItem{}
	history := []marker{}
	advance := func(state string) {
		mu.Lock()
		defer mu.Unlock()
		s.Time.Updated++
		now := s.Time.Updated
		var m marker
		switch state {
		case "running":
			if len(queue) != 1 {
				t.Fatalf("排队数 %d", len(queue))
			}
			m = marker{ID: queue[0].ID, Type: "user"}
			queue, s.Time.Busy = []inboxItem{}, &now
		case "succeeded", "interrupted":
			m = marker{ID: "msg_idle_" + state, Type: "idle", Outcome: state}
			s.Time.Idle = &now
		case "takeover":
			m = marker{ID: "msg_manual", Type: "user"}
			s.Time.Busy = &now
		default:
			t.Fatal("未知的模拟服务状态")
		}
		history = append([]marker{m}, history...)
	}
	d := mockDriver(t, workspace, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/skill":
			loaded := skill{ID: "active", Name: skillName, Path: filepath.Join(workspace, "enabled", "SKILL.md")}
			respond(t, w, map[string]any{"location": s.Location, "data": []skill{loaded}})
		case "GET /api/model":
			respond(t, w, map[string]any{"location": s.Location, "data": []any{map[string]any{
				"id": s.Model.ID, "providerID": s.Model.ProviderID, "enabled": true,
				"capabilities": map[string]any{"tools": true, "input": []string{"text", "image"}},
				"variants":     []any{map[string]string{"id": s.Model.Variant}},
			}}})
		case "POST /api/session":
			creates++
			var req struct {
				Location location `json:"location"`
				Model    modelRef `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Location != s.Location || req.Model != s.Model {
				t.Errorf("创建参数有误，%v", err)
			}
			respond(t, w, map[string]any{"data": s})
		case "GET /api/session/ses_test":
			respond(t, w, map[string]any{"data": s})
		case "GET /api/session/ses_test/inbox":
			respond(t, w, map[string]any{"data": queue})
		case "GET /api/session/ses_test/message":
			respond(t, w, map[string]any{"data": history, "cursor": map[string]any{}})
		case "GET /api/session/ses_test/permission", "GET /api/session/ses_test/form":
			respond(t, w, map[string]any{"data": []any{}})
		case "POST /api/session/ses_test/prompt":
			sends++
			var req struct {
				ID, Text, Delivery string
				Files              []fileInput
				Skills             []skill
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Delivery != "queue" || len(req.Skills) != 1 || req.Skills[0].ID != "active" {
				t.Errorf("发信参数有误，%v", err)
			}
			if sends == 1 {
				if len(req.Files) != 1 || req.Files[0].URI != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pic.Bytes()) {
					t.Error("初始图片未按原字节发送")
				}
			} else if req.Text != "继续" || len(req.Files) != 0 {
				t.Error("续接重复发送旧任务或图片")
			}
			item := inboxItem{SessionID: s.ID, ID: req.ID, Type: "user", Delivery: req.Delivery}
			queue = append(queue, item)
			respond(t, w, map[string]any{"data": item})
		case "POST /api/session/ses_test/interrupt":
			interrupts++
			if r.URL.Query().Get("resume") != "false" {
				t.Error("中断允许自动恢复")
			}
			respond(t, w, map[string]bool{"interrupted": true})
		default:
			t.Errorf("未预期的原生操作 %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	d.image = func(id string) ([]byte, error) {
		if id != "picture" {
			return nil, errors.New("未知的模拟图片")
		}
		return pic.Bytes(), nil
	}
	drivertest.Run(t, drivertest.Fixture{
		Driver: d, Workspace: workspace, Model: s.Model.name(), Level: s.Model.level(), ImageID: "picture", Advance: advance,
		Restart: func() agentflow.AgentDriver {
			if err := d.discovery.Close(); err != nil {
				t.Fatal(err)
			}
			var discovery Discovery
			t.Cleanup(func() {
				if err := discovery.Close(); err != nil {
					t.Error(err)
				}
			})
			next, err := discovery.Resolve(t.Context(), d.skillPath, d.image)
			if err != nil {
				t.Fatal(err)
			}
			return next
		},
		Writes: func() (int, int, int) {
			mu.Lock()
			defer mu.Unlock()
			return creates, sends, interrupts
		},
	})
}
