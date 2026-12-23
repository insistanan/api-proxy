package pirpc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/management/agentflow"
)

// SkillDirsFunc 返回已启用的 Pi 编排 Skill 目录。
type SkillDirsFunc func(context.Context) ([]string, error)

// ImageReader 按附件 ID 读取图片字节。
type ImageReader func(string) ([]byte, error)

// Driver 实现面向 Pi CLI (--mode rpc) 的受管执行驱动。
type Driver struct {
	binary    string
	configDir string
	scope     string
	skillDirs SkillDirsFunc
	readImage ImageReader

	mu       sync.Mutex
	sessions map[string]*rpcSession
}

// New 创建 Pi RPC 驱动；若本机未找到 pi 命令则返回错误。
func New(configDir string, skillDirs SkillDirsFunc, readImage ImageReader) (*Driver, error) {
	binary, err := exec.LookPath("pi")
	if err != nil {
		return nil, fmt.Errorf("未检测到本机 pi 命令，请先安装 Pi CLI")
	}
	if !filepath.IsAbs(configDir) {
		return nil, fmt.Errorf("Pi 配置目录须为绝对路径")
	}
	configDir = filepath.Clean(configDir)
	sum := sha256.Sum256([]byte(configDir))
	return &Driver{
		binary:    binary,
		configDir: configDir,
		scope:     "pi-rpc:" + hex.EncodeToString(sum[:12]),
		skillDirs: skillDirs,
		readImage: readImage,
		sessions:  make(map[string]*rpcSession),
	}, nil
}

func (d *Driver) ID() string    { return "pi" }
func (d *Driver) Scope() string { return d.scope }

func (d *Driver) Close() error {
	d.mu.Lock()
	sessions := d.sessions
	d.sessions = make(map[string]*rpcSession)
	d.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	return nil
}

func (d *Driver) Create(ctx context.Context, req agentflow.CreateSessionRequest) (agentflow.SessionIdentity, error) {
	workspace := filepath.Clean(strings.TrimSpace(req.Workspace))
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return agentflow.SessionIdentity{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "create", Reason: "工作区目录不存在或不可访问"}
	}
	var dirs []string
	if d.skillDirs != nil {
		dirs, err = d.skillDirs(ctx)
		if err != nil {
			return agentflow.SessionIdentity{}, err
		}
	}
	sessionID := "pi_" + strings.ToLower(rand.Text())
	level := strings.TrimSpace(req.ThinkingLevel)
	if level == "" {
		level = "default"
	}
	s, err := d.startRPCSession(ctx, sessionID, workspace, req.Model, false, dirs)
	if err != nil {
		return agentflow.SessionIdentity{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "create", Reason: "启动 Pi 会话失败：" + err.Error()}
	}
	identity, err := s.configure(ctx, req.Model, level, false)
	if err != nil && identity.SessionID == "" {
		s.close()
		return identity, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "configure", Reason: err.Error()}
	}
	d.mu.Lock()
	d.sessions[sessionID] = s
	d.mu.Unlock()
	if err != nil {
		return identity, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "configure", Reason: err.Error()}
	}
	return identity, nil
}

func (d *Driver) Send(ctx context.Context, req agentflow.SendRequest) (agentflow.SendReceipt, error) {
	level := strings.TrimSpace(req.ThinkingLevel)
	if level == "" {
		level = "default"
	}
	s, err := d.ensureSession(ctx, req.SessionID, req.Workspace)
	if err != nil {
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: err.Error()}
	}
	s.mu.Lock()
	if s.activeMsgID != "" {
		s.mu.Unlock()
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: "Pi 会话当前已有在途轮次"}
	}
	if req.PreviousIdle != "" && s.lastIdle != "" && s.lastIdle != req.PreviousIdle {
		s.mu.Unlock()
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: "Pi 会话边界已变化，请先核对原生会话"}
	}
	s.mu.Unlock()
	actual, err := s.configure(ctx, req.Model, level, req.KeepModel)
	if err != nil {
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: err.Error()}
	}
	level = actual.ThinkingLevel

	payload := map[string]any{
		"type":    "prompt",
		"message": req.Prompt,
	}
	if len(req.Images) > 0 {
		if d.readImage == nil {
			return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: "图片存储不可用"}
		}
		images := make([]map[string]string, 0, len(req.Images))
		for _, id := range req.Images {
			raw, err := d.readImage(id)
			if err != nil {
				return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: "读取任务图片失败"}
			}
			images = append(images, map[string]string{
				"type":     "image",
				"mimeType": http.DetectContentType(raw),
				"data":     base64.StdEncoding.EncodeToString(raw),
			})
		}
		payload["images"] = images
	}

	turn := &turnRecord{
		MessageID:     req.MessageID,
		PreviousIdle:  req.PreviousIdle,
		Model:         actual.Model,
		ThinkingLevel: level,
		Prompt:        req.Prompt,
	}
	s.mu.Lock()
	s.turns[req.MessageID] = turn
	s.activeMsgID = req.MessageID
	s.aborted = false
	s.mu.Unlock()

	resp, err := s.call(ctx, payload)
	if err != nil {
		// 断线或超时不代表未执行。保留原轮次，后续事件仍可用于对账。
		if resp.Type != "response" {
			return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: "send", Reason: "Pi 入队结果未确认：" + err.Error()}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if turn.Delivered {
			return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: "send", Reason: "Pi 已开始执行但入队响应异常，请核对原轮次"}
		}
		s.activeMsgID = ""
		delete(s.turns, req.MessageID)
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "send", Reason: "Pi 拒绝任务：" + err.Error()}
	}
	var result struct {
		Disposition string `json:"disposition"`
	}
	if err := json.Unmarshal(resp.Data, &result); err != nil || (result.Disposition != "started" && result.Disposition != "queued") {
		return agentflow.SendReceipt{}, &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: "send", Reason: "Pi 未确认任务进入模型轮次，请核对原生会话"}
	}
	s.mu.Lock()
	turn.Queued = true
	s.mu.Unlock()
	return agentflow.SendReceipt{Queued: true, MessageID: req.MessageID, Model: actual.Model, ThinkingLevel: level}, nil
}

func (d *Driver) Observe(ctx context.Context, req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	d.mu.Lock()
	s := d.sessions[req.SessionID]
	d.mu.Unlock()
	if s == nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "网关未持有该 Pi 会话进程，请核对原生会话"}, nil
	}
	if req.ConfigOnly {
		actual, err := s.state(ctx)
		if err != nil {
			return agentflow.ObserveResult{}, err
		}
		return agentflow.ObserveResult{State: agentflow.ObserveConfig, Model: actual.Model, ThinkingLevel: actual.ThinkingLevel}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.turns[req.MessageID]
	if turn == nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "未找到目标 Pi 轮次记录"}, nil
	}
	res := agentflow.ObserveResult{
		Delivered:     turn.Delivered,
		Model:         turn.Model,
		ThinkingLevel: turn.ThinkingLevel,
		Reason:        turn.Reason,
	}
	if turn.Ended {
		res.State = agentflow.ObserveEnded
		res.EndOutcome = turn.EndOutcome
		res.EndIdle = turn.EndIdle
		return res, nil
	}
	if s.closed {
		res.State = agentflow.ObserveUnknown
		if res.Reason == "" {
			res.Reason = "Pi 进程已退出，未收到正常结束事件"
		}
		return res, nil
	}
	if turn.Delivered {
		res.State = agentflow.ObserveRunning
	} else if turn.Queued {
		res.State = agentflow.ObserveQueued
	} else {
		res.State, res.Reason = agentflow.ObserveUnknown, "Pi 尚未确认原消息入队或投递"
	}
	return res, nil
}

func (d *Driver) Interrupt(ctx context.Context, req agentflow.InterruptRequest) (agentflow.InterruptResult, error) {
	d.mu.Lock()
	s := d.sessions[req.SessionID]
	d.mu.Unlock()
	if s == nil {
		return agentflow.InterruptResult{}, &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: "interrupt", Reason: "未找到运行中的 Pi 会话"}
	}
	s.mu.Lock()
	turn := s.turns[req.MessageID]
	if turn == nil {
		s.mu.Unlock()
		return agentflow.InterruptResult{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "interrupt", Reason: "目标 Pi 轮次不存在"}
	}
	if turn.Ended {
		s.mu.Unlock()
		return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
	}
	if s.activeMsgID != req.MessageID {
		s.mu.Unlock()
		return agentflow.InterruptResult{}, &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: "interrupt", Reason: "目标轮次已非当前活跃轮次"}
	}
	s.aborted = true
	s.mu.Unlock()

	if _, err := s.call(ctx, map[string]any{"type": "abort"}); err != nil {
		return agentflow.InterruptResult{}, &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: "interrupt", Reason: "中断 Pi 会话失败：" + err.Error()}
	}
	return agentflow.InterruptResult{Status: agentflow.InterruptInterrupted}, nil
}

// Current 返回指定 Pi 受管会话当前活跃轮次的来源事实，供本机 IPC 回连和反馈校验。
func (d *Driver) Current(_ context.Context, sessionID, workspace string) (agentflow.LocalSource, error) {
	d.mu.Lock()
	s := d.sessions[sessionID]
	d.mu.Unlock()
	if s == nil {
		return agentflow.LocalSource{}, fmt.Errorf("未找到活跃的 Pi 受管会话")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !agentflow.SameWorkspace(s.workspace, workspace) {
		return agentflow.LocalSource{}, fmt.Errorf("Pi 会话工作区不匹配")
	}
	turn := s.turns[s.activeMsgID]
	if turn == nil {
		return agentflow.LocalSource{}, fmt.Errorf("Pi 会话当前没有活跃轮次")
	}
	return agentflow.LocalSource{
		Client:        d.ID(),
		Scope:         d.Scope(),
		Workspace:     s.workspace,
		SessionID:     sessionID,
		MessageID:     turn.MessageID,
		PreviousIdle:  turn.PreviousIdle,
		Model:         turn.Model,
		ThinkingLevel: turn.ThinkingLevel,
		Prompt:        turn.Prompt,
		SelectedSkill: true,
	}, nil
}

func (d *Driver) ensureSession(ctx context.Context, sessionID, workspace string) (*rpcSession, error) {
	d.mu.Lock()
	s := d.sessions[sessionID]
	if s != nil {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			d.mu.Unlock()
			if !agentflow.SameWorkspace(s.workspace, workspace) {
				return nil, fmt.Errorf("Pi 会话工作区不匹配")
			}
			return s, nil
		}
	}
	d.mu.Unlock()

	var dirs []string
	if d.skillDirs != nil {
		var err error
		dirs, err = d.skillDirs(ctx)
		if err != nil {
			return nil, err
		}
	}
	resumed, err := d.startRPCSession(ctx, sessionID, filepath.Clean(workspace), "", true, dirs)
	if err != nil {
		return nil, fmt.Errorf("恢复 Pi 会话失败：%w", err)
	}
	d.mu.Lock()
	d.sessions[sessionID] = resumed
	d.mu.Unlock()
	return resumed, nil
}

func splitModel(raw string) (provider, id string, ok bool) {
	provider, id, ok = strings.Cut(strings.TrimSpace(raw), "/")
	if !ok || strings.TrimSpace(provider) == "" || strings.TrimSpace(id) == "" {
		return "", "", false
	}
	return strings.TrimSpace(provider), strings.TrimSpace(id), true
}
