package claudesdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/drivertest"
)

type mockClaudeWorld struct {
	mu           sync.Mutex
	configDir    string
	workspace    string
	skillPath    string
	creates      int
	sends        int
	interrupts   int
	lastSession  string
	lastWireUUID string
	lastModel    string
	lastEffort   string
	emit         func(any)
	activeSess   *claudeSession
	denied       chan string
}

func newMockClaudeWorld(t *testing.T, ws string) *mockClaudeWorld {
	t.Helper()
	return &mockClaudeWorld{
		denied:    make(chan string, 1),
		configDir: filepath.Join(t.TempDir(), "claude-home"),
		workspace: ws,
		skillPath: filepath.Join(t.TempDir(), "agent-orchestration", "SKILL.md"),
	}
}

func (w *mockClaudeWorld) newDriver(t *testing.T) *Driver {
	t.Helper()
	img := makeTestPNG(t)
	d := &Driver{
		binary:    "claude",
		configDir: w.configDir,
		scope:     "claude-sdk:test-scope",
		skillPaths: func(context.Context) ([]string, error) {
			return []string{w.skillPath}, nil
		},
		readImage: func(id string) ([]byte, error) {
			if id == "img_test_01" {
				return img, nil
			}
			return nil, fmt.Errorf("missing image %s", id)
		},
		sessions: make(map[string]*claudeSession),
	}
	d.spawn = func(_ context.Context, sessionID, workspace, model, effort string, resume bool) (*claudeSession, error) {
		return w.spawnMock(sessionID, workspace, model, effort, resume), nil
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func (w *mockClaudeWorld) spawnMock(sessionID, workspace, model, effort string, resume bool) *claudeSession {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	var writeMu sync.Mutex
	emit := func(v any) {
		raw, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = s2cW.Write(append(raw, '\n'))
		writeMu.Unlock()
	}

	curModel := stripProvider(model)
	if curModel == "" {
		curModel = "claude"
	}
	curEffort := effort
	if curEffort == "" || curEffort == agentflow.DefaultThinkingLevel {
		curEffort = "high"
	}

	w.mu.Lock()
	if !resume {
		w.creates++
	}
	w.lastSession = sessionID
	w.lastModel = curModel
	w.lastEffort = curEffort
	w.emit = emit
	w.mu.Unlock()

	go func() {
		defer s2cW.Close()
		scanner := bufio.NewScanner(c2sR)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var msg map[string]any
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				continue
			}
			switch msg["type"] {
			case "control_request":
				reqID, _ := msg["request_id"].(string)
				req, _ := msg["request"].(map[string]any)
				subtype, _ := req["subtype"].(string)
				switch subtype {
				case "initialize":
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response": map[string]any{
								"commands": []map[string]any{{"name": skillName}},
								"models": []map[string]any{
									{
										"value":                 "default",
										"resolvedModel":         "claude",
										"displayName":           "Default",
										"supportsEffort":        true,
										"supportedEffortLevels": []string{"low", "medium", "high", "max"},
									},
								},
							},
						},
					})
				case "get_context_usage":
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"model": curModel},
						},
					})
				case "get_settings":
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response": map[string]any{
								"effective": map[string]any{"effortLevel": curEffort},
							},
						},
					})
				case "set_model":
					target, _ := req["model"].(string)
					if target != "claude" {
						emit(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "error",
								"request_id": reqID,
								"error":      "unknown model: " + target,
							},
						})
						continue
					}
					curModel = target
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"model": curModel},
						},
					})
				case "apply_flag_settings":
					settings, _ := req["settings"].(map[string]any)
					if eff, ok := settings["effortLevel"].(string); ok && eff != "" {
						curEffort = eff
					}
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
						},
					})
				case "interrupt":
					w.mu.Lock()
					w.interrupts++
					w.mu.Unlock()
					emit(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   map[string]any{"still_queued": []any{}},
						},
					})
				}
			case "control_response":
				resp, _ := msg["response"].(map[string]any)
				inner, _ := resp["response"].(map[string]any)
				if inner["behavior"] == "deny" {
					w.denied <- fmt.Sprint(resp["request_id"])
				}
			case "user":
				uuid, _ := msg["uuid"].(string)
				w.mu.Lock()
				w.sends++
				w.lastWireUUID = uuid
				w.lastModel = curModel
				w.lastEffort = curEffort
				w.appendTranscriptLocked(sessionID, workspace, map[string]any{
					"type":        "user",
					"uuid":        uuid,
					"cwd":         workspace,
					"sessionId":   sessionID,
					"isSidechain": false,
					"message":     msg["message"],
				})
				w.mu.Unlock()
			}
		}
	}()
	sess := newClaudeSession(sessionID, workspace, nil, c2sW, s2cR, nil)
	w.mu.Lock()
	w.activeSess = sess
	w.mu.Unlock()
	return sess
}

func (w *mockClaudeWorld) appendTranscriptLocked(sessionID, workspace string, item any) {
	dir := filepath.Join(w.configDir, "projects", "test-proj")
	_ = os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, sessionID+".jsonl")
	raw, _ := json.Marshal(item)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func (w *mockClaudeWorld) advance(state string) {
	w.mu.Lock()
	emit := w.emit
	sess := w.activeSess
	sessionID := w.lastSession
	wireUUID := w.lastWireUUID
	model := w.lastModel
	effort := w.lastEffort
	ws := w.workspace
	flush := func() {
		if sess != nil {
			_, _ = sess.control(context.Background(), map[string]any{"subtype": "get_settings"})
		}
	}
	switch state {
	case "running":
		w.mu.Unlock()
		if emit != nil {
			emit(map[string]any{"type": "user", "uuid": wireUUID, "session_id": sessionID})
			flush()
		}
	case "succeeded":
		endUUID := newUUIDv4()
		w.appendTranscriptLocked(sessionID, ws, map[string]any{
			"type": "assistant", "uuid": newUUIDv4(), "cwd": ws, "sessionId": sessionID,
			"effort": effort, "message": map[string]any{"model": model, "stop_reason": "end_turn"},
		})
		w.appendTranscriptLocked(sessionID, ws, map[string]any{
			"type": "system", "subtype": "turn_duration", "uuid": endUUID, "cwd": ws, "sessionId": sessionID,
		})
		w.mu.Unlock()
		if emit != nil {
			emit(map[string]any{
				"type":              "result",
				"subtype":           "success",
				"is_error":          false,
				"uuid":              endUUID,
				"user_message_uuid": wireUUID,
			})
			flush()
		}
	case "interrupted":
		endUUID := newUUIDv4()
		w.appendTranscriptLocked(sessionID, ws, map[string]any{
			"type": "user", "uuid": newUUIDv4(), "cwd": ws, "sessionId": sessionID,
			"message": map[string]any{"role": "user", "content": "[Request interrupted by user]"},
		})
		w.appendTranscriptLocked(sessionID, ws, map[string]any{
			"type": "system", "subtype": "turn_duration", "uuid": endUUID, "cwd": ws, "sessionId": sessionID,
		})
		w.mu.Unlock()
		if emit != nil {
			emit(map[string]any{
				"type":              "result",
				"subtype":           "interrupted",
				"is_error":          false,
				"uuid":              endUUID,
				"user_message_uuid": wireUUID,
			})
			flush()
		}
	case "takeover":
		w.appendTranscriptLocked(sessionID, ws, map[string]any{
			"type": "user", "uuid": newUUIDv4(), "cwd": ws, "sessionId": sessionID,
			"message": map[string]any{"role": "user", "content": "manual takeover"},
		})
		w.mu.Unlock()
	default:
		w.mu.Unlock()
	}
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestClaudeDriverContract(t *testing.T) {
	ws := t.TempDir()
	world := newMockClaudeWorld(t, ws)
	drivertest.Run(t, drivertest.Fixture{
		Driver:    world.newDriver(t),
		Workspace: ws,
		Model:     "anthropic/claude",
		Level:     "high",
		ImageID:   "img_test_01",
		Advance:   world.advance,
		Restart:   func() agentflow.AgentDriver { return world.newDriver(t) },
		Writes: func() (int, int, int) {
			world.mu.Lock()
			defer world.mu.Unlock()
			return world.creates, world.sends, world.interrupts
		},
	})
}

func TestClaudeMergedResultDoesNotCompleteTurn(t *testing.T) {
	s := &claudeSession{
		turns: map[string]*turnRecord{
			"msg_apxf_1": {MessageID: "msg_apxf_1", Queued: true, Delivered: true},
		},
		wireToMsg:   map[string]string{"u1": "msg_apxf_1"},
		activeMsgID: "msg_apxf_1",
	}
	s.handleResult([]byte(`{"type":"result","subtype":"success","user_message_uuids":["u1","u2"],"uuid":"end-1"}`))
	if s.turns["msg_apxf_1"].Ended {
		t.Fatal("多条合并输入不应被认定为单一轮次完成")
	}
	if s.turns["msg_apxf_1"].Reason == "" {
		t.Fatal("合并输入后应记录核对原因")
	}
}

func TestClaudeControlRequestDenied(t *testing.T) {
	ws := t.TempDir()
	world := newMockClaudeWorld(t, ws)
	d := world.newDriver(t)
	id, err := d.Create(t.Context(), agentflow.CreateSessionRequest{
		Client: "claude", RunID: "r1", TurnID: "t1", Workspace: ws, Model: "anthropic/claude", ThinkingLevel: "high",
	})
	if err != nil {
		t.Fatalf("Create 失败：%v", err)
	}
	world.mu.Lock()
	emit := world.emit
	world.mu.Unlock()
	emit(map[string]any{"type": "control_request", "request_id": "perm-1", "request": map[string]any{"subtype": "can_use_tool"}})
	// 配置查询与权限回执可以交错，不能用前者代替后者的确认。
	d.mu.Lock()
	s := d.sessions[id.SessionID]
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.control(ctx, map[string]any{"subtype": "get_settings"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-world.denied:
		if got != "perm-1" {
			t.Fatalf("拒绝了错误的工具请求：%s", got)
		}
	case <-ctx.Done():
		t.Fatal("未拒绝未授权工具请求")
	}
}
