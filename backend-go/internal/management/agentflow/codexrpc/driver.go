package codexrpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/management/agentflow"
)

const skillName = "agent-orchestration"

// SkillPathsFunc 返回已启用的 Codex 编排 SKILL.md 路径列表。
type SkillPathsFunc func(context.Context) ([]string, error)

// ImageReader 按附件 ID 读取图片字节。
type ImageReader func(string) ([]byte, error)

type spawnFunc func(ctx context.Context, onNotify func(string, json.RawMessage), onServerReq func(json.RawMessage, string, json.RawMessage)) (*appServer, error)

type turnState struct {
	MessageID     string
	TurnID        string
	PreviousIdle  string
	Model         string
	ThinkingLevel string
	Prompt        string
	Queued        bool
	Delivered     bool
	Ended         bool
	EndOutcome    string
	Transient     bool
	Denied        bool
	EndIdle       string
	Reason        string
}

type threadState struct {
	ID            string
	Workspace     string
	SkillPath     string
	Model         string
	ThinkingLevel string
	ActiveMsgID   string
	ActiveTurnID  string
	LastIdle      string
	Turns         map[string]*turnState
}

func (th *threadState) findTurnLocked(turnID string) *turnState {
	if turnID != "" {
		for _, t := range th.Turns {
			if t.TurnID == turnID {
				return t
			}
		}
	}
	// turn/start 返回前通知可能先到；已有原生 ID 时不能把其他轮次的终态归给当前消息。
	if active := th.Turns[th.ActiveMsgID]; active != nil && (active.TurnID == "" || turnID == "") {
		return active
	}
	return nil
}

// Driver 实现面向 Codex CLI (codex app-server --stdio) 的受管执行驱动。
type Driver struct {
	binary     string
	codexHome  string
	scope      string
	skillPaths SkillPathsFunc
	readImage  ImageReader
	spawn      spawnFunc

	srvMu   sync.Mutex
	server  *appServer
	stateMu sync.Mutex
	threads map[string]*threadState
}

// New 创建 Codex App Server 驱动；若本机未找到 codex 命令则返回错误。
func New(codexHome string, skillPaths SkillPathsFunc, readImage ImageReader) (*Driver, error) {
	binary, err := exec.LookPath("codex")
	if err != nil {
		return nil, fmt.Errorf("未检测到本机 codex 命令，请先安装 Codex CLI")
	}
	if !filepath.IsAbs(codexHome) {
		return nil, fmt.Errorf("Codex 配置目录须为绝对路径")
	}
	codexHome = filepath.Clean(codexHome)
	sum := sha256.Sum256([]byte(codexHome))
	d := &Driver{
		binary:     binary,
		codexHome:  codexHome,
		scope:      "codex-app:" + hex.EncodeToString(sum[:12]),
		skillPaths: skillPaths,
		readImage:  readImage,
		threads:    make(map[string]*threadState),
	}
	d.spawn = d.spawnProcess
	return d, nil
}

func (d *Driver) ID() string    { return "codex" }
func (d *Driver) Scope() string { return d.scope }

func (d *Driver) Close() error {
	d.srvMu.Lock()
	srv := d.server
	d.server = nil
	d.srvMu.Unlock()
	if srv != nil {
		srv.close()
	}
	return nil
}

func (d *Driver) spawnProcess(ctx context.Context, onNotify func(string, json.RawMessage), onServerReq func(json.RawMessage, string, json.RawMessage)) (*appServer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd, err := rpcCommand(d.binary, []string{"app-server", "--stdio"})
	if err != nil {
		return nil, err
	}
	cmd.Env = append(os.Environ(), "CODEX_HOME="+d.codexHome)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	return newAppServer(cmd, stdin, stdout, onNotify, onServerReq), nil
}

func (d *Driver) ensureServer(ctx context.Context) (*appServer, error) {
	d.srvMu.Lock()
	defer d.srvMu.Unlock()
	if d.server != nil && !d.server.isClosed() {
		return d.server, nil
	}
	srv, err := d.spawn(ctx, d.handleNotification, d.handleServerRequest)
	if err != nil {
		return nil, err
	}
	initParams := map[string]any{
		"clientInfo": map[string]any{
			"name":    "api-proxy",
			"title":   "API Proxy AgentFlow",
			"version": "1.0.0",
		},
	}
	if _, err := srv.call(ctx, "initialize", initParams, nil); err != nil {
		srv.close()
		return nil, fmt.Errorf("初始化 Codex app-server 失败：%w", err)
	}
	if err := srv.notify("initialized", nil); err != nil {
		srv.close()
		return nil, fmt.Errorf("确认 Codex app-server 初始化失败：%w", err)
	}
	d.server = srv
	return srv, nil
}

func (d *Driver) Create(ctx context.Context, req agentflow.CreateSessionRequest) (agentflow.SessionIdentity, error) {
	var empty agentflow.SessionIdentity
	if req.Client != d.ID() || req.TurnID == "" {
		return empty, rejected("create", "创建 Codex 会话的轮次身份无效")
	}
	workspace := filepath.Clean(strings.TrimSpace(req.Workspace))
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return empty, rejected("create", "工作区目录不存在或不可访问")
	}
	srv, err := d.ensureServer(ctx)
	if err != nil {
		return empty, rejected("create", err.Error())
	}
	skillPath, err := d.loadedSkill(ctx, srv, workspace)
	if err != nil {
		return empty, rejected("skill", err.Error())
	}
	provider, slug, effort, err := d.resolveModelAndEffort(ctx, srv, req.Model, req.ThinkingLevel, false)
	if err != nil {
		return empty, rejected("model", err.Error())
	}
	config := map[string]any{"shell_environment_policy": map[string]any{
		"set": map[string]string{"API_PROXY_FLOW_CLIENT": "codex"},
	}}
	if effort != "" && effort != agentflow.DefaultThinkingLevel {
		config["model_reasoning_effort"] = effort
	}
	params := map[string]any{"cwd": workspace, "model": slug, "modelProvider": provider, "config": config}
	if inst := managedFlowInstructions(skillPath); inst != "" {
		params["developerInstructions"] = inst
	}
	var resp struct {
		Model           string `json:"model"`
		ModelProvider   string `json:"modelProvider"`
		ReasoningEffort string `json:"reasoningEffort"`
		CWD             string `json:"cwd"`
		Thread          struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	gotResp, err := srv.call(ctx, "thread/start", params, &resp)
	if err != nil {
		if gotResp {
			return empty, rejected("create", "Codex 创建会话失败："+err.Error())
		}
		return empty, uncertain("create", "Codex 创建会话结果未知："+err.Error())
	}
	threadID := strings.TrimSpace(resp.Thread.ID)
	if threadID == "" {
		return empty, uncertain("create", "Codex 未返回会话标识")
	}
	actualModel := reportedModel(resp.ModelProvider, resp.Model)
	actualEffort := firstNonEmpty(resp.ReasoningEffort, agentflow.DefaultThinkingLevel)

	d.stateMu.Lock()
	d.threads[threadID] = &threadState{
		ID:            threadID,
		Workspace:     workspace,
		SkillPath:     skillPath,
		Model:         actualModel,
		ThinkingLevel: actualEffort,
		Turns:         make(map[string]*turnState),
	}
	d.stateMu.Unlock()

	identity := agentflow.SessionIdentity{
		SessionID:     threadID,
		Model:         actualModel,
		ThinkingLevel: actualEffort,
	}
	if !agentflow.SameWorkspace(resp.CWD, workspace) {
		return identity, rejected("create", "Codex 新会话工作区不符，输入未发送")
	}
	if actualModel != provider+"/"+slug || (req.ThinkingLevel != "" && req.ThinkingLevel != agentflow.DefaultThinkingLevel && actualEffort != effort) {
		return identity, rejected("model", "Codex 新会话配置与请求不符，输入未发送")
	}
	return identity, nil
}

func (d *Driver) ensureThreadLoaded(ctx context.Context, srv *appServer, sessionID, workspace, skillPath string) (*threadState, error) {
	d.stateMu.Lock()
	th := d.threads[sessionID]
	d.stateMu.Unlock()
	if th != nil {
		if !agentflow.SameWorkspace(th.Workspace, workspace) {
			return nil, errors.New("Codex 会话工作区不匹配")
		}
		return th, nil
	}
	var checkResp struct {
		Thread struct {
			ID  string `json:"id"`
			CWD string `json:"cwd"`
		} `json:"thread"`
	}
	if gotResp, err := srv.call(ctx, "thread/read", map[string]any{"threadId": sessionID, "includeTurns": false}, &checkResp); err == nil {
		if checkResp.Thread.ID != sessionID || !agentflow.SameWorkspace(checkResp.Thread.CWD, workspace) {
			return nil, errors.New("Codex 会话标识或工作区不匹配")
		}
	} else if gotResp {
		return nil, fmt.Errorf("核对 Codex 会话失败：%w", err)
	}
	var resp struct {
		Model           string `json:"model"`
		ModelProvider   string `json:"modelProvider"`
		ReasoningEffort string `json:"reasoningEffort"`
		CWD             string `json:"cwd"`
		Thread          struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	resumeParams := map[string]any{
		"threadId":     sessionID,
		"excludeTurns": true,
		"config": map[string]any{
			"shell_environment_policy": map[string]any{
				"set": map[string]string{
					"API_PROXY_FLOW_CLIENT":     "codex",
					"API_PROXY_FLOW_SESSION_ID": sessionID,
				},
			},
		},
	}
	if inst := managedFlowInstructions(skillPath); inst != "" {
		resumeParams["developerInstructions"] = inst
	}
	gotResp, err := srv.call(ctx, "thread/resume", resumeParams, &resp)
	if err != nil {
		if gotResp {
			return nil, fmt.Errorf("恢复 Codex 会话失败：%w", err)
		}
		return nil, fmt.Errorf("无法连接 Codex 恢复会话：%w", err)
	}
	if strings.TrimSpace(resp.Thread.ID) != sessionID || !agentflow.SameWorkspace(resp.CWD, workspace) {
		return nil, errors.New("Codex 会话标识或工作区不匹配")
	}
	model := reportedModel(resp.ModelProvider, resp.Model)
	if model == "" {
		return nil, errors.New("无法确认 Codex 恢复后的模型")
	}
	th = &threadState{
		ID:            sessionID,
		Workspace:     filepath.Clean(resp.CWD),
		SkillPath:     skillPath,
		Model:         model,
		ThinkingLevel: firstNonEmpty(resp.ReasoningEffort, agentflow.DefaultThinkingLevel),
		Turns:         make(map[string]*turnState),
	}
	d.stateMu.Lock()
	d.threads[sessionID] = th
	d.stateMu.Unlock()
	return th, nil
}

// Current 返回指定 Codex 受管会话当前活跃轮次的来源事实，供本机 IPC 回连和反馈校验。
func (d *Driver) Current(_ context.Context, sessionID, workspace string) (agentflow.LocalSource, error) {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	th := d.threads[sessionID]
	if th == nil {
		return agentflow.LocalSource{}, fmt.Errorf("未找到活跃的 Codex 受管会话")
	}
	if !agentflow.SameWorkspace(th.Workspace, workspace) {
		return agentflow.LocalSource{}, fmt.Errorf("Codex 会话工作区不匹配")
	}
	turn := th.Turns[th.ActiveMsgID]
	if turn == nil {
		return agentflow.LocalSource{}, fmt.Errorf("Codex 会话当前没有活跃轮次")
	}
	return agentflow.LocalSource{
		Client:        d.ID(),
		Scope:         d.Scope(),
		Workspace:     th.Workspace,
		SessionID:     sessionID,
		MessageID:     turn.MessageID,
		PreviousIdle:  turn.PreviousIdle,
		Model:         turn.Model,
		ThinkingLevel: turn.ThinkingLevel,
		Prompt:        turn.Prompt,
		SelectedSkill: true,
	}, nil
}

func rejected(stage, reason string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: stage, Reason: reason}
}

func uncertain(stage, reason string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: stage, Reason: reason}
}

func codexEndIdle(turnID, messageID string) string {
	if id := strings.TrimSpace(turnID); id != "" {
		return "codex-idle-" + id
	}
	return "codex-idle-" + strings.TrimSpace(messageID)
}

func mapTurnStatus(status string) string {
	switch status {
	case "completed":
		return agentflow.OutcomeSucceeded
	case "interrupted":
		return agentflow.OutcomeInterrupted
	default:
		return agentflow.OutcomeFailed
	}
}

func reportedModel(provider, model string) string {
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if provider == "" || model == "" {
		return ""
	}
	return provider + "/" + model
}

func splitModel(raw string) (provider, slug string, ok bool) {
	provider, slug, ok = strings.Cut(strings.TrimSpace(raw), "/")
	provider, slug = strings.TrimSpace(provider), strings.TrimSpace(slug)
	if !ok || provider == "" || slug == "" {
		return "", "", false
	}
	return provider, slug, true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
