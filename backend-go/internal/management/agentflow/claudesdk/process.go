// Package claudesdk 负责 Claude Code CLI (-p --input-format stream-json --output-format stream-json) 本机受管会话协议，不持有编排业务状态。
package claudesdk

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
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"insistanan/api-proxy/internal/management/agentflow"
)

type controlResponsePayload struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
	ErrorCode string          `json:"error_code,omitempty"`
}

type sdkModelInfo struct {
	Value                 string   `json:"value"`
	ResolvedModel         string   `json:"resolvedModel"`
	DisplayName           string   `json:"displayName"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
}

type sdkInitResponse struct {
	Models   []sdkModelInfo `json:"models"`
	Commands []struct {
		Name string `json:"name"`
	} `json:"commands"`
}

type turnRecord struct {
	MessageID      string
	PreviousIdle   string
	Model          string
	ThinkingLevel  string
	Prompt         string
	Queued         bool
	Delivered      bool
	Ended          bool
	EndOutcome     string
	Transient      bool
	AssistantError string
	EndIdle        string
	Reason         string
	Registration   agentflow.LocalReceipt
}

type claudeSession struct {
	id          string
	workspace   string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	writeMu     sync.Mutex
	replies     sync.WaitGroup
	mu          sync.Mutex
	pending     map[string]chan controlResponsePayload
	nextReq     atomic.Int64
	closed      bool
	exitErr     error
	models      []sdkModelInfo
	hasSkill    bool
	curModel    string // 规范化 provider/model
	curLevel    string
	activeMsgID string
	aborted     bool
	lastIdle    string
	turns       map[string]*turnRecord
	wireToMsg   map[string]string
	flow        *flowBridge
}

func newClaudeSession(id, workspace string, cmd *exec.Cmd, stdin io.WriteCloser, stdout io.Reader, flow *flowBridge) *claudeSession {
	s := &claudeSession{
		flow:      flow,
		id:        id,
		workspace: workspace,
		cmd:       cmd,
		stdin:     stdin,
		pending:   make(map[string]chan controlResponsePayload),
		turns:     make(map[string]*turnRecord),
		wireToMsg: make(map[string]string),
	}
	go s.readLoop(stdout)
	if cmd != nil {
		go s.waitLoop()
	}
	return s
}

func (s *claudeSession) readLoop(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var header struct {
			Type      string          `json:"type"`
			RequestID string          `json:"request_id,omitempty"`
			Response  json.RawMessage `json:"response,omitempty"`
		}
		if err := json.Unmarshal([]byte(line), &header); err != nil {
			continue
		}
		switch header.Type {
		case "control_response":
			var resp controlResponsePayload
			if json.Unmarshal(header.Response, &resp) == nil && resp.RequestID != "" {
				s.deliverControlResponse(resp)
			}
		case "control_request":
			if header.RequestID != "" {
				s.replyControl(header.RequestID, []byte(line))
			}
		case "user":
			s.handleUserReplay([]byte(line))
		case "assistant":
			s.handleAssistant([]byte(line))
		case "result":
			s.handleResult([]byte(line))
		case "system":
			s.handleSystem([]byte(line))
		}
	}
	s.markClosed(scanner.Err())
}

func (s *claudeSession) waitLoop() {
	err := s.cmd.Wait()
	s.markClosed(err)
}

func (s *claudeSession) markClosed(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.flow != nil {
		s.flow.cancel()
	}
	s.exitErr = err
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
}

func (s *claudeSession) deliverControlResponse(resp controlResponsePayload) {
	s.mu.Lock()
	ch, ok := s.pending[resp.RequestID]
	if ok {
		delete(s.pending, resp.RequestID)
	}
	s.mu.Unlock()
	if ok {
		ch <- resp
		close(ch)
	}
}

func (s *claudeSession) replyControl(requestID string, raw []byte) {
	var msg struct {
		Request struct {
			Subtype string     `json:"subtype"`
			Server  string     `json:"server_name"`
			Message mcpMessage `json:"message"`
		} `json:"request"`
	}
	valid := json.Unmarshal(raw, &msg) == nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	// 读循环内绑定本轮，但不能在这里等待数据库或写管道：对端也可能正写入控制响应。
	turn := s.turns[s.activeMsgID]
	if valid && msg.Request.Subtype == "can_use_tool" && turn != nil {
		turn.Reason = "Claude Code 有工具权限未获批准，请核对任务执行情况"
	}
	s.replies.Go(func() {
		if valid && msg.Request.Subtype == "mcp_message" && msg.Request.Server == flowServer && s.flow != nil {
			s.writeControl(requestID, map[string]any{"mcp_response": s.handleMCP(msg.Request.Message, turn)})
			return
		}
		s.writeControl(requestID, map[string]any{"behavior": "deny", "message": "受管编排模式不自动放行未授权工具请求"})
	})
}

func (s *claudeSession) writeControl(requestID string, response map[string]any) {
	payload := map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "success", "request_id": requestID, "response": response},
	}
	if err := s.writeJSON(payload); err != nil {
		log.Printf("[AgentFlow-ClaudeSDK] 控制响应写回失败: %v", err)
	}
}

func (s *claudeSession) resolveTurnLocked(wireOrMsgID string) *turnRecord {
	if wireOrMsgID == "" {
		return nil
	}
	if turn := s.turns[wireOrMsgID]; turn != nil {
		return turn
	}
	if msgID := s.wireToMsg[wireOrMsgID]; msgID != "" {
		return s.turns[msgID]
	}
	return nil
}

func (s *claudeSession) handleUserReplay(raw []byte) {
	var msg struct {
		UUID        string `json:"uuid"`
		IsSynthetic bool   `json:"isSynthetic"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.IsSynthetic {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if turn := s.resolveTurnLocked(msg.UUID); turn != nil {
		turn.Delivered = true
		return
	}
	if turn := s.turns[s.activeMsgID]; turn != nil {
		turn.Delivered = true
	}
}

func (s *claudeSession) handleAssistant(raw []byte) {
	var msg struct {
		Error           string `json:"error"`
		ParentToolUseID string `json:"parent_tool_use_id"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ParentToolUseID != "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if turn := s.turns[s.activeMsgID]; turn != nil {
		turn.Delivered = true
		// 中间错误不是终态，下一条成功消息会清除它。
		turn.AssistantError = msg.Error
	}
}

func (s *claudeSession) handleSystem(raw []byte) {
	var msg struct {
		Subtype string `json:"subtype"`
		Model   string `json:"model"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	if msg.Subtype == "init" && strings.TrimSpace(msg.Model) != "" {
		s.mu.Lock()
		s.curModel = qualifyModel(msg.Model)
		s.mu.Unlock()
	}
}

func (s *claudeSession) handleResult(raw []byte) {
	var res struct {
		Subtype           string            `json:"subtype"`
		IsError           bool              `json:"is_error"`
		APIErrorStatus    int               `json:"api_error_status"`
		PermissionDenials []json.RawMessage `json:"permission_denials"`
		Result            string            `json:"result"`
		Errors            []string          `json:"errors"`
		UUID              string            `json:"uuid"`
		UserMessageUUID   string            `json:"user_message_uuid"`
		UserMessageUUIDs  []string          `json:"user_message_uuids"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var turn *turnRecord
	if len(res.UserMessageUUIDs) > 1 {
		// 多条输入被合并为一个结果时，不把该结果认定为单一目标轮次的独立完成。
		for _, id := range res.UserMessageUUIDs {
			if t := s.resolveTurnLocked(id); t != nil {
				t.Reason = "Claude Code 合并了多条输入，请核对原生会话"
				if s.activeMsgID == t.MessageID {
					s.activeMsgID = ""
				}
			}
		}
		if slices.Contains(res.UserMessageUUIDs, s.activeMsgID) {
			s.activeMsgID = ""
		}
		return
	}
	if res.UserMessageUUID != "" {
		turn = s.resolveTurnLocked(res.UserMessageUUID)
	} else if len(res.UserMessageUUIDs) == 1 {
		turn = s.resolveTurnLocked(res.UserMessageUUIDs[0])
	} else if s.activeMsgID != "" {
		turn = s.turns[s.activeMsgID]
	}
	if turn == nil || turn.Ended {
		return
	}

	turn.Delivered = true
	turn.Ended = true
	idleSuffix := strings.TrimSpace(res.UUID)
	if idleSuffix == "" {
		idleSuffix = turn.MessageID
	}
	turn.EndIdle = "claude-idle-" + idleSuffix
	s.lastIdle = turn.EndIdle

	switch {
	case s.aborted || res.Subtype == "interrupted":
		turn.EndOutcome = agentflow.OutcomeInterrupted
	case res.IsError || (res.Subtype != "" && res.Subtype != "success"):
		turn.EndOutcome = agentflow.OutcomeFailed
		serviceError := agentflow.TransientStatus(res.APIErrorStatus) || res.APIErrorStatus == 0 && turn.AssistantError == "server_error"
		turn.Transient = serviceError && turn.Reason == "" && len(res.PermissionDenials) == 0 && (res.Subtype == "success" || res.Subtype == "error_during_execution")
		if len(res.Errors) > 0 {
			turn.Reason = strings.Join(res.Errors, "; ")
		} else if strings.TrimSpace(res.Result) != "" {
			turn.Reason = strings.TrimSpace(res.Result)
		}
	default:
		turn.EndOutcome = agentflow.OutcomeSucceeded
	}
	if len(res.PermissionDenials) > 0 && turn.Reason == "" {
		turn.Reason = "Claude Code 有工具权限未获批准，请核对任务执行情况"
	}
	s.aborted = false
	if s.activeMsgID == turn.MessageID {
		s.activeMsgID = ""
	}
}

func (s *claudeSession) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("Claude Code 会话进程已退出")
	}
	_, err = s.stdin.Write(append(raw, '\n'))
	return err
}

func (s *claudeSession) control(ctx context.Context, request map[string]any) (controlResponsePayload, error) {
	reqID := fmt.Sprintf("req-%d", s.nextReq.Add(1))
	ch := make(chan controlResponsePayload, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return controlResponsePayload{}, errors.New("Claude Code 会话进程已退出")
	}
	s.pending[reqID] = ch
	s.mu.Unlock()

	err := s.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    request,
	})
	if err != nil {
		s.mu.Lock()
		delete(s.pending, reqID)
		s.mu.Unlock()
		return controlResponsePayload{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return controlResponsePayload{}, errors.New("Claude Code 会话进程在响应前退出")
		}
		if resp.Subtype != "success" {
			msg := strings.TrimSpace(resp.Error)
			if msg == "" {
				msg = "Claude Code 控制请求失败"
			}
			return resp, errors.New(msg)
		}
		return resp, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, reqID)
		s.mu.Unlock()
		return controlResponsePayload{}, ctx.Err()
	}
}

func (s *claudeSession) close() {
	s.markClosed(nil)
	if s.cmd != nil && s.cmd.Process != nil {
		if err := s.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("[AgentFlow][ClaudeSDK] 结束子进程失败: %v", err)
		}
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	s.replies.Wait()
}
