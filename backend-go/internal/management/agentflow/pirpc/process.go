// Package pirpc 负责 Pi CLI (--mode rpc) 本机受管会话协议，不持有编排业务状态。
package pirpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"insistanan/api-proxy/internal/management/agentflow"
)

type rpcResponse struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type rpcEvent struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Command string `json:"command,omitempty"`
	Success bool   `json:"success,omitempty"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Aborted bool   `json:"aborted,omitempty"`
}

type turnRecord struct {
	MessageID     string
	PreviousIdle  string
	Model         string
	ThinkingLevel string
	Prompt        string
	Delivered     bool
	Ended         bool
	EndOutcome    string
	EndIdle       string
	Reason        string
}

type rpcSession struct {
	id            string
	workspace     string
	sessionFile   string
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	writeMu       sync.Mutex
	mu            sync.Mutex
	pending       map[string]chan rpcResponse
	nextReq       atomic.Int64
	closed        bool
	exitErr       error
	model         string
	thinkingLevel string
	activeMsgID   string
	aborted       bool
	lastIdle      string
	turns         map[string]*turnRecord
}

func startRPCSession(ctx context.Context, binary, sessionID, workspace, model, level string, resume bool, skillDirs []string) (*rpcSession, error) {
	args := []string{"--mode", "rpc"}
	if resume {
		args = append(args, "--session", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if level != "" && level != "default" {
		args = append(args, "--thinking", level)
	}
	for _, dir := range skillDirs {
		if strings.TrimSpace(dir) != "" {
			args = append(args, "--skill", dir)
		}
	}
	cmd := exec.Command(binary, args...)
	cmd.Dir = workspace
	cmd.Env = append(os.Environ(),
		"API_PROXY_FLOW_CLIENT=pi",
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
	s := &rpcSession{
		id:            sessionID,
		workspace:     workspace,
		cmd:           cmd,
		stdin:         stdin,
		pending:       make(map[string]chan rpcResponse),
		model:         model,
		thinkingLevel: level,
		turns:         make(map[string]*turnRecord),
	}
	go s.readLoop(stdout)
	go s.waitLoop()

	if err := s.syncState(ctx); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *rpcSession) readLoop(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev rpcEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Type == "response" && ev.ID != "" {
			var resp rpcResponse
			if err := json.Unmarshal([]byte(line), &resp); err == nil {
				s.deliverResponse(resp)
			}
			continue
		}
		s.handleEvent(ev)
	}
}

func (s *rpcSession) waitLoop() {
	err := s.cmd.Wait()
	s.mu.Lock()
	s.closed = true
	s.exitErr = err
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
	s.mu.Unlock()
}

func (s *rpcSession) deliverResponse(resp rpcResponse) {
	s.mu.Lock()
	ch, ok := s.pending[resp.ID]
	if ok {
		delete(s.pending, resp.ID)
	}
	s.mu.Unlock()
	if ok {
		ch <- resp
		close(ch)
	}
}

func (s *rpcSession) handleEvent(ev rpcEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.turns[s.activeMsgID]
	if turn == nil {
		return
	}
	switch ev.Type {
	case "agent_start", "turn_start":
		turn.Delivered = true
	case "agent_settled":
		s.finishTurnLocked(turn, ev)
	case "agent_end":
		if ev.Aborted || s.aborted {
			s.finishTurnLocked(turn, ev)
		}
	case "error":
		if ev.Error != "" {
			turn.Reason = ev.Error
		} else if ev.Message != "" {
			turn.Reason = ev.Message
		}
	}
}

func (s *rpcSession) finishTurnLocked(turn *turnRecord, ev rpcEvent) {
	if turn.Ended {
		return
	}
	turn.Delivered = true
	turn.Ended = true
	turn.EndIdle = "pi-idle-" + turn.MessageID
	s.lastIdle = turn.EndIdle
	switch {
	case ev.Aborted || s.aborted:
		turn.EndOutcome = agentflow.OutcomeInterrupted
	case ev.Error != "" || turn.Reason != "":
		turn.EndOutcome = agentflow.OutcomeFailed
		if turn.Reason == "" {
			turn.Reason = ev.Error
		}
	default:
		turn.EndOutcome = agentflow.OutcomeSucceeded
	}
	s.aborted = false
	s.activeMsgID = ""
}

func (s *rpcSession) call(ctx context.Context, payload map[string]any) (rpcResponse, error) {
	id := fmt.Sprintf("req-%d", s.nextReq.Add(1))
	payload["id"] = id
	raw, err := json.Marshal(payload)
	if err != nil {
		return rpcResponse{}, err
	}
	ch := make(chan rpcResponse, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return rpcResponse{}, errors.New("Pi 会话进程已退出")
	}
	s.pending[id] = ch
	s.mu.Unlock()

	s.writeMu.Lock()
	_, writeErr := s.stdin.Write(append(raw, '\n'))
	s.writeMu.Unlock()
	if writeErr != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return rpcResponse{}, writeErr
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return rpcResponse{}, errors.New("Pi 会话进程在响应前退出")
		}
		if !resp.Success {
			msg := strings.TrimSpace(resp.Error)
			if msg == "" {
				msg = "Pi RPC 命令执行失败"
			}
			return resp, errors.New(msg)
		}
		return resp, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return rpcResponse{}, ctx.Err()
	}
}

func (s *rpcSession) syncState(ctx context.Context) error {
	resp, err := s.call(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return err
	}
	var state struct {
		SessionID     string `json:"sessionId"`
		SessionFile   string `json:"sessionFile"`
		ThinkingLevel string `json:"thinkingLevel"`
		Model         struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		} `json:"model"`
	}
	if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &state) == nil {
		s.mu.Lock()
		if state.SessionFile != "" {
			s.sessionFile = state.SessionFile
		}
		if state.Model.Provider != "" && state.Model.ID != "" {
			s.model = state.Model.Provider + "/" + state.Model.ID
		}
		if state.ThinkingLevel != "" && s.thinkingLevel != "default" {
			s.thinkingLevel = state.ThinkingLevel
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *rpcSession) close() {
	s.writeMu.Lock()
	_ = s.stdin.Close()
	s.writeMu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		if err := s.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("[AgentFlow][PiRPC] 结束子进程失败: %v", err)
		}
	}
}
