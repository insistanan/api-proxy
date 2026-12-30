package agentflow

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DSHDriver 使用 DSH 的 ACP v1 stdio 配置。每个原生会话独占一个连接，断开后不重放 prompt。
type DSHDriver struct {
	binary, home string
	mu           sync.Mutex
	sessions     map[string]*acpSession
	closed       bool
}

type acpSession struct {
	cmd                         *exec.Cmd
	stdin                       io.WriteCloser
	scanner                     *bufio.Scanner
	workspace, id, model, level string
	writeMu                     sync.Mutex
	seq                         int
	mu                          sync.Mutex
	message, idle               string
	result                      ObserveResult
	cancelled                   bool
	expire                      *time.Timer
	closed                      sync.Once
}

func NewDSHDriver(home string) (*DSHDriver, error) {
	binary, err := exec.LookPath("dsh")
	if err != nil {
		return nil, errors.New("未检测到支持 ACP 的 dsh 命令")
	}
	return &DSHDriver{binary: binary, home: home, sessions: make(map[string]*acpSession)}, nil
}
func (d *DSHDriver) ID() string { return "dsh" }
func (d *DSHDriver) Scope() string {
	return fmt.Sprintf("dsh-acp:%x", sha256.Sum256([]byte(WorkspaceKey(d.home))))
}
func (d *DSHDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	sessions := d.sessions
	d.sessions = nil
	d.mu.Unlock()
	for _, s := range sessions {
		s.close()
		s.mu.Lock()
		if s.expire != nil {
			s.expire.Stop()
		}
		s.mu.Unlock()
	}
	return nil
}
func (s *acpSession) close() {
	s.closed.Do(func() {
		_ = s.stdin.Close()
		TerminateProcess(s.cmd, "DSH")
	})
}
func (s *acpSession) write(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return json.NewEncoder(s.stdin).Encode(v)
}

type acpResponse struct {
	Protocol int    `json:"protocolVersion"`
	Session  string `json:"sessionId"`
	Options  []struct {
		ID    string `json:"id"`
		Value string `json:"currentValue"`
	} `json:"configOptions"`
	Stop string `json:"stopReason"`
}

type acpFrame struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Error   json.RawMessage `json:"error"`
	Result  *acpResponse    `json:"result"`
	Params  struct {
		Session string `json:"sessionId"`
		Update  struct {
			Kind    string          `json:"sessionUpdate"`
			Message string          `json:"messageId"`
			Content json.RawMessage `json:"content"`
		} `json:"update"`
	} `json:"params"`
}

func (s *acpSession) request(method string, params any) error {
	s.seq++
	return s.write(map[string]any{"jsonrpc": "2.0", "method": method, "id": s.seq, "params": params})
}

// 只接受关联请求的完成帧和最后一条 assistant 文字；工具、思考和权限请求都不是交付。
func (s *acpSession) receive() (*acpResponse, string, error) {
	var answer strings.Builder
	var message string
	for s.scanner.Scan() {
		var f acpFrame
		if err := json.Unmarshal(s.scanner.Bytes(), &f); err != nil {
			return nil, "", fmt.Errorf("DSH ACP 帧无效: %w", err)
		}
		if f.Version != "2.0" {
			return nil, "", errors.New("DSH ACP 协议版本无效")
		}
		if f.Method == "" {
			if string(f.ID) != fmt.Sprint(s.seq) || f.Result == nil || len(f.Error) != 0 {
				return nil, "", errors.New("DSH 未确认 ACP 请求")
			}
			return f.Result, answer.String(), nil
		}
		if len(f.ID) > 0 {
			reply := map[string]any{"jsonrpc": "2.0", "id": f.ID}
			if f.Method == "session/request_permission" {
				reply["result"] = map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
			} else {
				reply["error"] = map[string]any{"code": -32601, "message": "Unsupported method"}
			}
			if err := s.write(reply); err != nil {
				return nil, "", err
			}
			continue
		}
		u := f.Params.Update
		if f.Method != "session/update" || f.Params.Session != s.id || s.id == "" {
			continue
		}
		if u.Kind == "tool_call" {
			message = ""
			answer.Reset()
		}
		if u.Kind != "agent_message_chunk" {
			continue
		}
		if u.Message == "" {
			return nil, "", errors.New("DSH 缺少消息标识")
		}
		if message != u.Message {
			message = u.Message
			answer.Reset()
		}
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(u.Content, &content); err != nil || content.Type != "text" {
			return nil, "", errors.New("DSH 回复不是有效文字")
		}
		if answer.Len()+len(content.Text) > MaxContentBytes+512 {
			return nil, "", errors.New("DSH 交付超出限制")
		}
		answer.WriteString(content.Text)
	}
	if err := s.scanner.Err(); err != nil {
		return nil, "", err
	}
	return nil, "", io.ErrUnexpectedEOF
}

func (s *acpSession) call(method string, params any) (*acpResponse, error) {
	if err := s.request(method, params); err != nil {
		return nil, err
	}
	r, _, err := s.receive()
	return r, err
}
func (s *acpSession) configure(r *acpResponse, model, level string) error {
	for _, key := range []string{"model", "reasoning_effort", "verify"} {
		s.model, s.level = "", DefaultThinkingLevel
		for _, opt := range r.Options {
			switch opt.ID {
			case "model":
				var route []string
				if json.Unmarshal([]byte(opt.Value), &route) != nil || len(route) != 2 || strings.Contains(route[0], "/") {
					return errors.New("DSH 不支持该模型标识格式")
				}
				s.model = route[0] + "/" + route[1]
			case "reasoning_effort":
				s.level = FirstNonEmpty(opt.Value, DefaultThinkingLevel)
			}
		}
		var value string
		switch {
		case key == "model" && model != "" && s.model != model:
			provider, slug, ok := SplitModel(model)
			if !ok {
				return errors.New("DSH 模型无效")
			}
			raw, err := json.Marshal([]string{provider, slug})
			if err != nil {
				return err
			}
			value = string(raw)
		case key == "reasoning_effort" && level != "" && level != DefaultThinkingLevel && s.level != level:
			value = level
		default:
			continue
		}
		var err error
		r, err = s.call("session/set_config_option", map[string]string{"sessionId": s.id, "configId": key, "value": value})
		if err != nil {
			return err
		}
	}
	if !matchesConfiguration(model, FirstNonEmpty(level, DefaultThinkingLevel), s.model, s.level) {
		return errors.New("DSH 未确认模型或思考等级")
	}
	return nil
}

func (d *DSHDriver) Create(ctx context.Context, req CreateSessionRequest) (SessionIdentity, error) {
	var empty SessionIdentity
	if req.Client != d.ID() || validateWorkspacePath(req.Workspace) != nil || ctx.Err() != nil {
		return empty, RejectedError("create", "DSH 创建请求无效")
	}
	cmd, err := RPCCommand(d.binary, []string{"--profile", "acp"}, "DSH")
	if err != nil {
		return empty, RejectedError("create", err.Error())
	}
	cmd.Dir = req.Workspace
	cmd.Env = append(os.Environ(), "DSH_HOME="+d.home)
	stdin, stdout, err := StartProcess(cmd)
	if err != nil {
		return empty, RejectedError("create", "无法启动 DSH ACP")
	}
	s := &acpSession{cmd: cmd, stdin: stdin, scanner: bufio.NewScanner(stdout), workspace: req.Workspace}
	s.scanner.Buffer(nil, 8<<20)
	go func() {
		if err := cmd.Wait(); err != nil {
			s.mu.Lock()
			if s.result.State == ObserveQueued {
				s.result = ObserveResult{State: ObserveUnknown, Reason: "DSH 进程异常退出，请核对原会话"}
			}
			s.mu.Unlock()
		}
	}()
	retained := false
	defer func() {
		if !retained {
			s.close()
		}
	}()
	stop := context.AfterFunc(ctx, s.close)
	defer stop()
	init, err := s.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if err != nil || init.Protocol != 1 {
		return empty, RejectedError("create", "DSH 未确认 ACP v1，请核对 acp 配置")
	}
	r, err := s.call("session/new", map[string]any{"cwd": req.Workspace, "mcpServers": []string{}})
	if err != nil || !validIdentity(r.Session) {
		return empty, UnknownError("create", "DSH 新会话未确认，未发送任务")
	}
	s.id = r.Session
	if err := s.configure(r, req.Model, req.ThinkingLevel); err != nil {
		return SessionIdentity{SessionID: s.id}, RejectedError("model", err.Error())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !stop() || ctx.Err() != nil || d.closed || d.sessions[s.id] != nil {
		return empty, UnknownError("create", "DSH 会话不可用或标识重复")
	}
	d.sessions[s.id] = s
	d.expireIdle(s)
	retained = true
	return SessionIdentity{SessionID: s.id, Model: s.model, ThinkingLevel: s.level}, nil
}

// 每个 ACP 连接独占一个进程；只保留短期空闲连接，绝不在长任务期间清退。
func (d *DSHDriver) expireIdle(s *acpSession) {
	s.expire = time.AfterFunc(30*time.Minute, func() {
		d.mu.Lock()
		if d.sessions[s.id] == s {
			delete(d.sessions, s.id)
		}
		d.mu.Unlock()
		s.close()
	})
}

func (d *DSHDriver) session(id, workspace string) *acpSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.sessions[id]
	if s == nil || !SameWorkspace(s.workspace, workspace) {
		return nil
	}
	return s
}
func (d *DSHDriver) Send(ctx context.Context, req SendRequest) (SendReceipt, error) {
	s := d.session(req.SessionID, req.Workspace)
	if s == nil || req.Client != d.ID() || req.MessageID == "" || len(req.Images) > 0 || ctx.Err() != nil {
		return SendReceipt{}, RejectedError("send", "DSH 会话不可用或任务包含不支持的图片")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.message != req.PreviousMessageID || s.idle != req.PreviousIdle || s.message != "" && s.result.State != ObserveEnded || !req.KeepModel && !matchesConfiguration(req.Model, FirstNonEmpty(req.ThinkingLevel, DefaultThinkingLevel), s.model, s.level) {
		return SendReceipt{}, RejectedError("send", "DSH 会话边界或模型配置不符")
	}
	if !s.expire.Stop() {
		return SendReceipt{}, RejectedError("send", "DSH 空闲连接已释放，请核对原会话")
	}
	s.message, s.cancelled, s.result = req.MessageID, false, ObserveResult{State: ObserveQueued}
	stop := context.AfterFunc(ctx, s.close)
	err := s.request("session/prompt", map[string]any{"sessionId": s.id, "prompt": []map[string]string{{"type": "text", "text": nativePrompt(req)}}})
	if !stop() || err != nil {
		d.expireIdle(s)
		s.result = ObserveResult{State: ObserveUnknown, Reason: "DSH 请求结果未确认"}
		return SendReceipt{}, UnknownError("send", s.result.Reason)
	}
	go s.settle(d)
	return SendReceipt{Queued: true, MessageID: req.MessageID, Model: s.model, ThinkingLevel: s.level}, nil
}
func (s *acpSession) settle(d *DSHDriver) {
	r, text, err := s.receive()
	s.mu.Lock()
	defer s.mu.Unlock()
	d.expireIdle(s)
	if err != nil || r.Stop == "" {
		s.result = ObserveResult{State: ObserveUnknown, Reason: "DSH 未返回本轮结束证据，请核对原会话"}
		return
	}
	s.idle = "dsh-idle-" + s.message
	s.result = nativeResult(s.message, s.idle, text)
	if s.cancelled || r.Stop == "cancelled" {
		s.result.Reason = "DSH 轮次已中断"
		s.result.EndOutcome = OutcomeInterrupted
		s.result.Delivery = ""
	} else if r.Stop != "end_turn" {
		s.result.EndOutcome = OutcomeFailed
		s.result.Delivery = ""
		s.result.Reason = "DSH 未正常完成任务"
	}
}
func (d *DSHDriver) Observe(_ context.Context, req ObserveRequest) (ObserveResult, error) {
	s := d.session(req.SessionID, req.Workspace)
	unknown := ObserveResult{State: ObserveUnknown, Reason: "无法核对 DSH 原生轮次"}
	if s == nil {
		return unknown, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.ConfigOnly {
		return ObserveResult{State: ObserveConfig, Model: s.model, ThinkingLevel: s.level}, nil
	}
	if req.MessageID != s.message {
		return unknown, nil
	}
	return s.result, nil
}
func (d *DSHDriver) Interrupt(ctx context.Context, req InterruptRequest) (InterruptResult, error) {
	s := d.session(req.SessionID, req.Workspace)
	if s == nil {
		return InterruptResult{}, UnknownError("interrupt", "DSH 会话不可用")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.MessageID != s.message || s.message == "" {
		return InterruptResult{}, RejectedError("interrupt", "DSH 轮次不符")
	}
	if s.result.State == ObserveEnded {
		return InterruptResult{Status: InterruptAlreadyEnded}, nil
	}
	s.cancelled = true
	stop := context.AfterFunc(ctx, s.close)
	defer stop()
	if err := s.write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": s.id}}); err != nil {
		return InterruptResult{}, UnknownError("interrupt", "DSH 中断结果未确认")
	}
	return InterruptResult{Status: InterruptInterrupted}, nil
}
