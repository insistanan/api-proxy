package claudesdk

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/management/agentflow"
)

const skillName = "agent-orchestration"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// SkillPathsFunc 返回已启用的 Claude Code 编排 SKILL.md 路径列表。
type SkillPathsFunc func(context.Context) ([]string, error)

// ImageReader 按附件 ID 读取图片字节。
type ImageReader func(string) ([]byte, error)

type spawnSessionFunc func(ctx context.Context, sessionID, workspace, model, effort string, resume bool) (*claudeSession, error)

// Driver 实现面向 Claude Code CLI (stream-json) 的受管执行驱动。
type Driver struct {
	binary     string
	configDir  string
	scope      string
	skillPaths SkillPathsFunc
	readImage  ImageReader
	submit     SubmitFunc
	spawn      spawnSessionFunc

	mu       sync.Mutex
	sessions map[string]*claudeSession
}

// New 创建 Claude Code 受管驱动；若本机未找到 claude 命令则返回错误。
func New(configDir string, skillPaths SkillPathsFunc, readImage ImageReader, submit SubmitFunc) (*Driver, error) {
	if submit == nil {
		return nil, errors.New("Claude Code 编排反馈通道不可用")
	}
	binary, err := exec.LookPath("claude")
	if err != nil {
		return nil, fmt.Errorf("未检测到本机 claude 命令，请先安装 Claude Code CLI")
	}
	if !filepath.IsAbs(configDir) {
		return nil, fmt.Errorf("Claude Code 配置目录须为绝对路径")
	}
	configDir = filepath.Clean(configDir)
	sum := sha256.Sum256([]byte(configDir))
	d := &Driver{
		binary:     binary,
		configDir:  configDir,
		scope:      "claude-sdk:" + hex.EncodeToString(sum[:12]),
		skillPaths: skillPaths,
		readImage:  readImage,
		submit:     submit,
		sessions:   make(map[string]*claudeSession),
	}
	d.spawn = d.startProcess
	return d, nil
}

func (d *Driver) ID() string    { return "claude" }
func (d *Driver) Scope() string { return d.scope }

func (d *Driver) Close() error {
	d.mu.Lock()
	sessions := d.sessions
	d.sessions = make(map[string]*claudeSession)
	d.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	return nil
}

func (d *Driver) startProcess(ctx context.Context, sessionID, workspace, model, effort string, resume bool) (*claudeSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--replay-user-messages",
		"--permission-prompts", "host",
		"--mcp-config", flowMCPConfig,
		"--allowedTools", flowToolName,
		"--append-system-prompt", flowInstructions,
	}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	if raw := stripProvider(model); raw != "" {
		args = append(args, "--model", raw)
	}
	if effort != "" && effort != agentflow.DefaultThinkingLevel {
		args = append(args, "--effort", effort)
	}
	cmd, err := rpcCommand(d.binary, args)
	if err != nil {
		return nil, err
	}
	cmd.Dir = workspace
	cmd.Env = append(os.Environ(),
		"CLAUDE_CONFIG_DIR="+d.configDir,
		"API_PROXY_FLOW_CLIENT=claude",
		"API_PROXY_FLOW_SESSION_ID="+sessionID,
	)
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
	return newClaudeSession(sessionID, workspace, cmd, stdin, stdout, newFlowBridge(d.scope, d.submit)), nil
}

func (d *Driver) Create(ctx context.Context, req agentflow.CreateSessionRequest) (agentflow.SessionIdentity, error) {
	var empty agentflow.SessionIdentity
	if req.Client != d.ID() || req.TurnID == "" {
		return empty, rejected("create", "创建 Claude Code 会话的轮次身份无效")
	}
	workspace := filepath.Clean(strings.TrimSpace(req.Workspace))
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return empty, rejected("create", "工作区目录不存在或不可访问")
	}
	if d.skillPaths != nil {
		if _, err := d.skillPaths(ctx); err != nil {
			return empty, rejected("skill", err.Error())
		}
	}
	sessionID := newUUIDv4()
	level := firstNonEmpty(req.ThinkingLevel, agentflow.DefaultThinkingLevel)
	s, err := d.spawn(ctx, sessionID, workspace, req.Model, level, false)
	if err != nil {
		return empty, rejected("create", "启动 Claude Code 会话失败："+err.Error())
	}
	identity, err := d.initAndVerify(ctx, s, req.Model, level, true)
	if err != nil {
		if identity.SessionID == "" {
			s.close()
			return empty, rejected("configure", err.Error())
		}
		d.mu.Lock()
		d.sessions[sessionID] = s
		d.mu.Unlock()
		return identity, rejected("configure", err.Error())
	}
	d.mu.Lock()
	d.sessions[sessionID] = s
	d.mu.Unlock()
	return identity, nil
}

func (d *Driver) ensureSession(ctx context.Context, sessionID, workspace string) (*claudeSession, error) {
	d.mu.Lock()
	s := d.sessions[sessionID]
	if s != nil {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			d.mu.Unlock()
			if !agentflow.SameWorkspace(s.workspace, workspace) {
				return nil, errors.New("Claude Code 会话工作区不匹配")
			}
			return s, nil
		}
	}
	d.mu.Unlock()

	cleanWS := filepath.Clean(strings.TrimSpace(workspace))
	info, err := os.Stat(cleanWS)
	if err != nil || !info.IsDir() {
		return nil, errors.New("工作区目录不存在或不可访问")
	}
	if path := d.findTranscriptFile(sessionID); path != "" {
		if !transcriptMatchesWorkspace(path, cleanWS) {
			return nil, errors.New("Claude Code 会话工作区不匹配")
		}
	}
	resumed, err := d.spawn(ctx, sessionID, cleanWS, "", "", true)
	if err != nil {
		return nil, fmt.Errorf("恢复 Claude Code 会话失败：%w", err)
	}
	if _, err := d.initAndVerify(ctx, resumed, "", "", true); err != nil {
		resumed.close()
		return nil, err
	}
	d.mu.Lock()
	d.sessions[sessionID] = resumed
	d.mu.Unlock()
	return resumed, nil
}

func (d *Driver) Send(ctx context.Context, req agentflow.SendRequest) (agentflow.SendReceipt, error) {
	var empty agentflow.SendReceipt
	if req.Client != d.ID() || strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.MessageID) == "" || strings.TrimSpace(req.Prompt) == "" {
		return empty, rejected("send", "Claude Code 发送参数无效")
	}
	if d.skillPaths != nil {
		if _, err := d.skillPaths(ctx); err != nil {
			return empty, rejected("skill", err.Error())
		}
	}
	s, err := d.ensureSession(ctx, req.SessionID, req.Workspace)
	if err != nil {
		return empty, rejected("send", err.Error())
	}
	s.mu.Lock()
	if s.activeMsgID != "" {
		s.mu.Unlock()
		return empty, rejected("send", "Claude Code 会话当前已有在途轮次")
	}
	if req.PreviousIdle != "" && s.lastIdle != "" && s.lastIdle != req.PreviousIdle {
		s.mu.Unlock()
		return empty, rejected("send", "Claude Code 会话边界已变化，请先核对原生会话")
	}
	s.mu.Unlock()

	level := firstNonEmpty(req.ThinkingLevel, agentflow.DefaultThinkingLevel)
	actualModel, actualLevel, err := s.configure(ctx, req.Model, level, req.KeepModel)
	if err != nil {
		return empty, rejected("send", err.Error())
	}
	content, err := d.buildMessageContent(req.Prompt, req.Images)
	if err != nil {
		return empty, rejected("send", err.Error())
	}

	wireID := messageUUID(req.MessageID)
	turn := &turnRecord{
		MessageID:     req.MessageID,
		PreviousIdle:  req.PreviousIdle,
		Model:         actualModel,
		ThinkingLevel: actualLevel,
		Prompt:        req.Prompt,
		Queued:        true,
	}
	s.mu.Lock()
	if s.activeMsgID != "" || s.closed {
		s.mu.Unlock()
		return empty, rejected("send", "Claude Code 会话已关闭或有其他在途轮次")
	}
	s.turns[req.MessageID] = turn
	s.wireToMsg[wireID] = req.MessageID
	s.activeMsgID = req.MessageID
	s.aborted = false
	s.mu.Unlock()

	userMsg := map[string]any{
		"type":       "user",
		"uuid":       wireID,
		"session_id": req.SessionID,
		"message":    map[string]any{"role": "user", "content": content},
	}
	if err := s.writeJSON(userMsg); err != nil {
		// 写入失败不能证明子进程未收到输入；保留映射，以便回放或落盘记录对账。
		return empty, uncertain("send", "Claude Code 发送结果未确认："+err.Error())
	}
	return agentflow.SendReceipt{
		Queued:        true,
		MessageID:     req.MessageID,
		Model:         actualModel,
		ThinkingLevel: actualLevel,
	}, nil
}

func (d *Driver) buildMessageContent(prompt string, imageIDs []string) (any, error) {
	if len(imageIDs) == 0 {
		return prompt, nil
	}
	if d.readImage == nil {
		return nil, errors.New("图片存储不可用")
	}
	blocks := make([]map[string]any, 0, len(imageIDs)+1)
	blocks = append(blocks, map[string]any{"type": "text", "text": prompt})
	for _, id := range imageIDs {
		raw, err := d.readImage(id)
		if err != nil {
			return nil, errors.New("读取任务图片失败")
		}
		mime := http.DetectContentType(raw)
		if (mime != "image/png" && mime != "image/jpeg") || len(raw) > agentflow.MaxImageBytes {
			return nil, errors.New("图片格式或大小无效")
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mime,
				"data":       base64.StdEncoding.EncodeToString(raw),
			},
		})
	}
	return blocks, nil
}

func rejected(stage, reason string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverRejected, Stage: stage, Reason: reason}
}

func uncertain(stage, reason string) error {
	return &agentflow.DriverError{Kind: agentflow.DriverUnknown, Stage: stage, Reason: reason}
}

func qualifyModel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return trimmed
	}
	return "anthropic/" + trimmed
}

func stripProvider(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if _, after, ok := strings.Cut(trimmed, "/"); ok {
		return strings.TrimSpace(after)
	}
	return trimmed
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// messageUUID 将网关预留的 msg_apxf_* 确定性映射为 RFC 4122 UUIDv5，便于重启后从磁盘会话日志反查同一消息。
func messageUUID(messageID string) string {
	trimmed := strings.TrimSpace(messageID)
	if uuidPattern.MatchString(trimmed) {
		return strings.ToLower(trimmed)
	}
	sum := sha1.Sum([]byte("api-proxy-agentflow-claude:" + trimmed))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}
