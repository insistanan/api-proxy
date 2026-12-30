package codexrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/drivertest"
)

type mockCodexStore struct {
	mu           sync.Mutex
	workspace    string
	skillPath    string
	provider     string
	model        string
	effort       string
	lastDevInst  string
	creates      int
	sends        int
	interrupts   int
	threads      map[string]*mockThread
	activeNotify func(method string, params any)
	notified     chan struct{}
	lastThreadID string
	lastTurnID   string
	lastMsgID    string
	declined     []string
}

type mockThread struct {
	ID       string
	CWD      string
	Provider string
	Model    string
	Effort   string
	Turns    []historyTurn
}

func newMockCodexStore(workspace, skillPath string) *mockCodexStore {
	return &mockCodexStore{
		workspace: workspace,
		skillPath: skillPath,
		provider:  "local",
		model:     "gpt-6.3-astra",
		effort:    "high",
		threads:   make(map[string]*mockThread),
	}
}

func (m *mockCodexStore) newDriver(t *testing.T) *Driver {
	t.Helper()
	img := makeTestPNG(t)
	d := &Driver{
		binary:    "codex",
		codexHome: filepath.Join(t.TempDir(), "codex-home"),
		scope:     "codex-app:test-scope",
		skillPaths: func(context.Context) ([]string, error) {
			return []string{m.skillPath}, nil
		},
		readImage: func(id string) ([]byte, error) {
			if id == "img_test_01" {
				return img, nil
			}
			return nil, fmt.Errorf("missing image %s", id)
		},
		threads: make(map[string]*threadState),
	}
	d.spawn = func(_ context.Context, onNotify func(string, json.RawMessage), onServerReq func(json.RawMessage, string, json.RawMessage)) (*appServer, error) {
		return m.attach(onNotify, onServerReq), nil
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func (m *mockCodexStore) attach(onNotify func(string, json.RawMessage), onServerReq func(json.RawMessage, string, json.RawMessage)) *appServer {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	var writeMu sync.Mutex
	sendJSON := func(v any) {
		raw, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = s2cW.Write(append(raw, '\n'))
		writeMu.Unlock()
	}
	notified := make(chan struct{}, 8)
	m.mu.Lock()
	m.notified = notified
	m.activeNotify = func(method string, params any) {
		sendJSON(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
		<-notified
	}
	m.mu.Unlock()
	wrappedNotify := func(method string, params json.RawMessage) {
		onNotify(method, params)
		notified <- struct{}{}
	}

	go func() {
		defer s2cW.Close()
		scanner := bufio.NewScanner(c2sR)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var req rpcEnvelope
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				continue
			}
			if req.Method == "" {
				// 客户端对服务端审批请求的回复
				var reply struct {
					Decision string `json:"decision"`
				}
				if json.Unmarshal(req.Result, &reply) == nil && reply.Decision != "" {
					m.mu.Lock()
					m.declined = append(m.declined, reply.Decision)
					m.mu.Unlock()
				}
				continue
			}
			if len(req.ID) == 0 || string(req.ID) == "null" {
				continue
			}
			result, rpcErr := m.handleCall(req.Method, req.Params)
			resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				resp["result"] = result
			}
			sendJSON(resp)
		}
	}()
	return newAppServer(nil, c2sW, s2cR, wrappedNotify, onServerReq)
}

func (m *mockCodexStore) handleCall(method string, params json.RawMessage) (any, *rpcError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "initialize":
		return map[string]any{"userAgent": "codex-test", "codexHome": "/tmp/codex"}, nil
	case "config/read":
		return map[string]any{
			"config": map[string]any{
				"model":                  m.model,
				"model_provider":         m.provider,
				"model_reasoning_effort": m.effort,
				"model_providers":        map[string]any{m.provider: map[string]any{}},
			},
		}, nil
	case "model/list":
		return map[string]any{
			"data": []map[string]any{
				{
					"id":                     m.model,
					"model":                  m.model,
					"displayName":            m.model,
					"isDefault":              true,
					"defaultReasoningEffort": "medium",
					"inputModalities":        []string{"text", "image"},
					"supportedReasoningEfforts": []map[string]string{
						{"reasoningEffort": "low"},
						{"reasoningEffort": "medium"},
						{"reasoningEffort": "high"},
					},
				},
			},
		}, nil
	case "skills/list":
		return map[string]any{
			"data": []map[string]any{
				{
					"skills": []map[string]any{
						{"name": skillName, "path": m.skillPath, "enabled": true},
					},
				},
			},
		}, nil
	case "thread/start":
		var p struct {
			CWD                   string         `json:"cwd"`
			Model                 string         `json:"model"`
			ModelProvider         string         `json:"modelProvider"`
			DeveloperInstructions string         `json:"developerInstructions"`
			Config                map[string]any `json:"config"`
		}
		_ = json.Unmarshal(params, &p)
		m.creates++
		m.lastDevInst = p.DeveloperInstructions
		id := fmt.Sprintf("11111111-2222-4333-8444-%012d", m.creates)
		effort, _ := p.Config["model_reasoning_effort"].(string)
		th := &mockThread{ID: id, CWD: p.CWD, Provider: p.ModelProvider, Model: p.Model, Effort: effort}
		m.threads[id] = th
		m.lastThreadID = id
		return map[string]any{
			"thread":          map[string]any{"id": id},
			"cwd":             th.CWD,
			"model":           th.Model,
			"modelProvider":   th.Provider,
			"reasoningEffort": th.Effort,
		}, nil
	case "thread/resume":
		var p struct {
			ThreadID string `json:"threadId"`
		}
		_ = json.Unmarshal(params, &p)
		th := m.threads[p.ThreadID]
		if th == nil {
			return nil, &rpcError{Code: -32000, Message: "thread not found"}
		}
		// 模拟真实 Codex 行为：首轮未落盘前不存在 rollout 文件，此时 thread/resume 会报错。
		if len(th.Turns) == 0 {
			return nil, &rpcError{Code: -32600, Message: "no rollout found for thread id " + p.ThreadID}
		}
		return map[string]any{
			"thread":          map[string]any{"id": th.ID},
			"cwd":             th.CWD,
			"model":           th.Model,
			"modelProvider":   th.Provider,
			"reasoningEffort": th.Effort,
		}, nil
	case "thread/read":
		var p struct {
			ThreadID     string `json:"threadId"`
			IncludeTurns bool   `json:"includeTurns"`
		}
		_ = json.Unmarshal(params, &p)
		th := m.threads[p.ThreadID]
		if th == nil {
			return nil, &rpcError{Code: -32000, Message: "thread not found"}
		}
		var turns []historyTurn
		if p.IncludeTurns {
			turns = append(turns, th.Turns...)
		}
		return map[string]any{
			"thread": map[string]any{
				"id":              th.ID,
				"cwd":             th.CWD,
				"model":           th.Model,
				"modelProvider":   th.Provider,
				"reasoningEffort": th.Effort,
				"turns":           turns,
			},
		}, nil
	case "turn/start":
		var p struct {
			ThreadID            string `json:"threadId"`
			ClientUserMessageID string `json:"clientUserMessageId"`
			Model               string `json:"model"`
			Effort              string `json:"effort"`
		}
		_ = json.Unmarshal(params, &p)
		th := m.threads[p.ThreadID]
		if th == nil {
			return nil, &rpcError{Code: -32000, Message: "thread not found"}
		}
		m.sends++
		turnID := fmt.Sprintf("turn-%d", m.sends)
		if p.Model != "" {
			th.Model = p.Model
		}
		if p.Effort != "" {
			th.Effort = p.Effort
		}
		th.Turns = append(th.Turns, historyTurn{
			ID:     turnID,
			Status: "inProgress",
			Items: []struct {
				Type     string `json:"type"`
				ClientID string `json:"clientId"`
			}{{Type: "userMessage", ClientID: p.ClientUserMessageID}},
		})
		m.lastThreadID, m.lastTurnID, m.lastMsgID = th.ID, turnID, p.ClientUserMessageID
		return map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress"}}, nil
	case "turn/interrupt":
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
		}
		_ = json.Unmarshal(params, &p)
		m.interrupts++
		return map[string]any{}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}

func (m *mockCodexStore) advance(state string) {
	m.mu.Lock()
	th := m.threads[m.lastThreadID]
	notify := m.activeNotify
	turnID := m.lastTurnID
	if th != nil && len(th.Turns) > 0 {
		last := &th.Turns[len(th.Turns)-1]
		switch state {
		case "running":
			m.mu.Unlock()
			if notify != nil {
				notify("turn/started", map[string]any{
					"threadId": th.ID,
					"turn":     map[string]any{"id": turnID, "status": "inProgress"},
				})
			}
			return
		case "succeeded":
			last.Status = "completed"
			m.mu.Unlock()
			if notify != nil {
				notify("turn/completed", map[string]any{
					"threadId": th.ID,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				})
			}
			return
		case "interrupted":
			last.Status = "interrupted"
			m.mu.Unlock()
			if notify != nil {
				notify("turn/completed", map[string]any{
					"threadId": th.ID,
					"turn":     map[string]any{"id": turnID, "status": "interrupted"},
				})
			}
			return
		case "takeover":
			th.Turns = append(th.Turns, historyTurn{ID: "turn-takeover", Status: "completed"})
			m.mu.Unlock()
			return
		}
	}
	m.mu.Unlock()
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCodexDriverContract(t *testing.T) {
	ws := t.TempDir()
	skillPath := filepath.Join(t.TempDir(), "agent-orchestration", "SKILL.md")
	store := newMockCodexStore(ws, skillPath)
	drivertest.Run(t, drivertest.Fixture{
		Driver:    store.newDriver(t),
		Workspace: ws,
		Model:     "local/gpt-6.3-astra",
		Level:     "high",
		ImageID:   "img_test_01",
		Advance:   store.advance,
		Restart:   func() agentflow.AgentDriver { return store.newDriver(t) },
		Writes: func() (int, int, int) {
			store.mu.Lock()
			defer store.mu.Unlock()
			return store.creates, store.sends, store.interrupts
		},
	})
}

func TestCodexApprovalRequestDeclined(t *testing.T) {
	ws := t.TempDir()
	skillPath := filepath.Join(t.TempDir(), "agent-orchestration", "SKILL.md")
	store := newMockCodexStore(ws, skillPath)
	d := store.newDriver(t)

	srv, err := d.ensureServer(t.Context())
	if err != nil {
		t.Fatalf("ensureServer 失败：%v", err)
	}
	d.handleServerRequest(json.RawMessage(`99`), "item/commandExecution/requestApproval", json.RawMessage(`{}`))
	// 通过同步调用确保管道已冲刷
	_, _ = srv.call(t.Context(), "config/read", map[string]any{}, nil)

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.declined) != 1 || store.declined[0] != "decline" {
		t.Fatalf("未拒绝服务端审批请求：%v", store.declined)
	}
}

func TestCodexApprovalFlowCommandWhitelist(t *testing.T) {
	ws := t.TempDir()
	// 路径中故意包含含 0xA0 UTF-8 字节的汉字“配置”，验证分词不误拆多字节字符。
	skillPath := filepath.Join(t.TempDir(), "配置目录", "agent-orchestration", "SKILL.md")
	flowPy := filepath.Join(filepath.Dir(skillPath), "scripts", "flow.py")
	reqFile := filepath.Join(t.TempDir(), "api-proxy-review-01.json")
	otherPy := filepath.Join(t.TempDir(), "evil", "flow.py")

	store := newMockCodexStore(ws, skillPath)
	d := store.newDriver(t)
	id, err := d.Create(t.Context(), agentflow.CreateSessionRequest{
		Client:        "codex",
		Workspace:     ws,
		Model:         "local/gpt-6.3-astra",
		ThinkingLevel: "high",
		TurnID:        "turn-approval-1",
	})
	if err != nil {
		t.Fatalf("Create 失败：%v", err)
	}
	store.mu.Lock()
	devInst := store.lastDevInst
	store.mu.Unlock()
	if !strings.Contains(devInst, flowPy) || !strings.Contains(devInst, "require_escalated") {
		t.Fatalf("thread/start 未注入受管编排开发者指引：%q", devInst)
	}
	srv, err := d.ensureServer(t.Context())
	if err != nil {
		t.Fatalf("ensureServer 失败：%v", err)
	}

	cwdURI := "file:///" + strings.TrimPrefix(filepath.ToSlash(ws), "/")
	innerCmd := fmt.Sprintf("python -X utf8 '%s' connect --lookup --input-file '%s' --remove-input", flowPy, reqFile)
	psShlexCmd := fmt.Sprintf(`'powershell.exe' -Command "%s"`, strings.ReplaceAll(innerCmd, `\`, `\\`))
	bashCmd := fmt.Sprintf(`bash -lc "python3 -X utf8 '%s' progress --input-file '%s'"`, flowPy, reqFile)
	pyLauncherCmd := fmt.Sprintf(`py -3 -X utf8 "%s" finish --input-file "%s" --remove-input`, flowPy, reqFile)

	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name:   "受管轮次只读历史",
			params: map[string]any{"threadId": id.SessionID, "cwd": ws, "command": strings.Replace(innerCmd, "connect --lookup", "history", 1)},
			want:   "accept",
		},
		{
			name: "直接执行 flow.py",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  innerCmd,
			},
			want: "accept",
		},
		{
			name: "PowerShell 包装与 file URI cwd 与 commandActions 匹配",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      cwdURI,
				"command":  psShlexCmd,
				"commandActions": []map[string]any{
					{"type": "unknown", "command": innerCmd},
				},
			},
			want: "accept",
		},
		{
			name: "bash 包装与 python3",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  bashCmd,
			},
			want: "accept",
		},
		{
			name: "py -3 启动器",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  pyLauncherCmd,
			},
			want: "accept",
		},
		{
			name: "拒绝命令链拼接",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  innerCmd + "; whoami",
			},
			want: "decline",
		},
		{
			name: "拒绝子命令替换",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  fmt.Sprintf("python -X utf8 '%s' connect --input-file '$(whoami)'", flowPy),
			},
			want: "decline",
		},
		{
			name: "拒绝非受管路径脚本",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  fmt.Sprintf("python -X utf8 '%s' connect --input-file '%s'", otherPy, reqFile),
			},
			want: "decline",
		},
		{
			name: "拒绝 python -c 任意执行",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  "python -c 'print(1)'",
			},
			want: "decline",
		},
		{
			name: "拒绝未知动作",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  fmt.Sprintf("python -X utf8 '%s' unknown --input-file '%s'", flowPy, reqFile),
			},
			want: "decline",
		},
		{
			name: "拒绝相对路径 input-file",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  fmt.Sprintf("python -X utf8 '%s' connect --input-file 'req.json'", flowPy),
			},
			want: "decline",
		},
		{
			name: "拒绝不匹配工作区",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      t.TempDir(),
				"command":  innerCmd,
			},
			want: "decline",
		},
		{
			name: "拒绝未知会话",
			params: map[string]any{
				"threadId": "unknown-thread",
				"cwd":      ws,
				"command":  innerCmd,
			},
			want: "decline",
		},
		{
			name: "拒绝带网络审批上下文",
			params: map[string]any{
				"threadId":               id.SessionID,
				"cwd":                    ws,
				"command":                innerCmd,
				"networkApprovalContext": map[string]any{"host": "example.com"},
			},
			want: "decline",
		},
		{
			name: "拒绝 stdin 类型审批",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"kind":     "stdin",
				"command":  innerCmd,
			},
			want: "decline",
		},
		{
			name: "拒绝 commandActions 不一致",
			params: map[string]any{
				"threadId": id.SessionID,
				"cwd":      ws,
				"command":  innerCmd,
				"commandActions": []map[string]any{
					{"type": "unknown", "command": innerCmd},
					{"type": "unknown", "command": "whoami"},
				},
			},
			want: "decline",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.params)
			if err != nil {
				t.Fatalf("序列化参数失败：%v", err)
			}
			store.mu.Lock()
			before := len(store.declined)
			store.mu.Unlock()

			d.handleServerRequest(json.RawMessage(fmt.Sprintf("%d", 200+i)), "item/commandExecution/requestApproval", raw)
			_, _ = srv.call(t.Context(), "config/read", map[string]any{}, nil)

			store.mu.Lock()
			got := ""
			if len(store.declined) > before {
				got = store.declined[len(store.declined)-1]
			}
			store.mu.Unlock()
			if got != tc.want {
				t.Fatalf("审批结果不符：want %q, got %q", tc.want, got)
			}
		})
	}
}
