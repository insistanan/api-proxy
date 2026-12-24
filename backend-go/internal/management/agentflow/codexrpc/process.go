// Package codexrpc 负责 Codex CLI (app-server --stdio) 本机受管会话协议，不持有编排业务状态。
package codexrpc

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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return fmt.Sprintf("Codex RPC 错误 (%d)", e.Code)
}

type rpcEnvelope struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcResponse struct {
	Result json.RawMessage
	Error  *rpcError
}

type appServer struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	mu         sync.Mutex
	pending    map[string]chan rpcResponse
	nextReq    atomic.Int64
	closed     bool
	exitErr    error
	onNotify   func(method string, params json.RawMessage)
	onServerID func(id json.RawMessage, method string, params json.RawMessage)
}

func newAppServer(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.Reader, onNotify func(string, json.RawMessage), onServerReq func(json.RawMessage, string, json.RawMessage)) *appServer {
	s := &appServer{
		cmd:        cmd,
		stdin:      stdin,
		pending:    make(map[string]chan rpcResponse),
		onNotify:   onNotify,
		onServerID: onServerReq,
	}
	go s.readLoop(stdout)
	if cmd != nil {
		go s.waitLoop()
	}
	return s
}

func (s *appServer) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *appServer) readLoop(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg rpcEnvelope
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 && string(msg.ID) != "null" {
				if s.onServerID != nil {
					s.onServerID(msg.ID, msg.Method, msg.Params)
				}
			} else if s.onNotify != nil {
				s.onNotify(msg.Method, msg.Params)
			}
			continue
		}
		if len(msg.ID) > 0 && string(msg.ID) != "null" {
			s.deliverResponse(normalizeID(msg.ID), rpcResponse{Result: msg.Result, Error: msg.Error})
		}
	}
	s.markClosed(nil)
}

func (s *appServer) waitLoop() {
	err := s.cmd.Wait()
	s.markClosed(err)
}

func (s *appServer) markClosed(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.exitErr = err
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
}

func (s *appServer) deliverResponse(id string, resp rpcResponse) {
	s.mu.Lock()
	ch, ok := s.pending[id]
	if ok {
		delete(s.pending, id)
	}
	s.mu.Unlock()
	if ok {
		ch <- resp
		close(ch)
	}
}

func (s *appServer) sendRaw(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.isClosed() {
		return errors.New("Codex app-server 进程已退出")
	}
	_, err = s.stdin.Write(append(raw, '\n'))
	return err
}

func (s *appServer) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return s.sendRaw(msg)
}

func (s *appServer) reply(id json.RawMessage, result any, rpcErr *rpcError) error {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		msg["error"] = rpcErr
	} else {
		msg["result"] = result
	}
	return s.sendRaw(msg)
}

func (s *appServer) call(ctx context.Context, method string, params any, out any) (bool, error) {
	reqNum := s.nextReq.Add(1)
	idKey := strconv.FormatInt(reqNum, 10)
	ch := make(chan rpcResponse, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, errors.New("Codex app-server 进程已退出")
	}
	s.pending[idKey] = ch
	s.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      reqNum,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := s.sendRaw(msg); err != nil {
		s.mu.Lock()
		delete(s.pending, idKey)
		s.mu.Unlock()
		return false, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return false, errors.New("Codex app-server 在响应前退出")
		}
		if resp.Error != nil {
			return true, resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return true, fmt.Errorf("解析 Codex %s 响应失败：%w", method, err)
			}
		}
		return true, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, idKey)
		s.mu.Unlock()
		return false, ctx.Err()
	}
}

func (s *appServer) close() {
	s.writeMu.Lock()
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	s.writeMu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		if err := s.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("[AgentFlow][CodexRPC] 结束子进程失败: %v", err)
		}
	}
	s.markClosed(nil)
}

func normalizeID(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return trimmed
}
