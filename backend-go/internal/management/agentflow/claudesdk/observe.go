package claudesdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

func (d *Driver) Observe(ctx context.Context, req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	d.mu.Lock()
	s := d.sessions[req.SessionID]
	d.mu.Unlock()
	if s == nil {
		if req.ConfigOnly {
			return d.observeConfigFromTranscript(req)
		}
		return d.observeFromTranscript(req), nil
	}
	if req.ConfigOnly {
		s.mu.Lock()
		model, level, closed := s.curModel, s.curLevel, s.closed
		s.mu.Unlock()
		if closed {
			return d.observeConfigFromTranscript(req)
		}
		if refreshedModel, refreshedLevel, err := d.readEffectiveConfig(ctx, s, nil); err == nil {
			model, level = refreshedModel, refreshedLevel
		}
		return agentflow.ObserveResult{State: agentflow.ObserveConfig, Model: model, ThinkingLevel: level}, nil
	}
	s.mu.Lock()
	turn := s.turns[req.MessageID]
	closed := s.closed
	if turn != nil {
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
			s.mu.Unlock()
			return res, nil
		}
		if !closed {
			if turn.Delivered {
				res.State = agentflow.ObserveRunning
			} else if turn.Queued {
				res.State = agentflow.ObserveQueued
			} else {
				res.State, res.Reason = agentflow.ObserveUnknown, "Claude Code 尚未确认原消息入队或投递"
			}
			s.mu.Unlock()
			return res, nil
		}
		s.mu.Unlock()
		if disk := d.observeFromTranscript(req); disk.State == agentflow.ObserveEnded {
			return disk, nil
		}
		res.State = agentflow.ObserveUnknown
		if res.Reason == "" {
			res.Reason = "Claude Code 进程已退出，未收到正常结束事件"
		}
		return res, nil
	}
	s.mu.Unlock()
	return d.observeFromTranscript(req), nil
}

func (d *Driver) Interrupt(ctx context.Context, req agentflow.InterruptRequest) (agentflow.InterruptResult, error) {
	d.mu.Lock()
	s := d.sessions[req.SessionID]
	d.mu.Unlock()
	if s == nil {
		if disk := d.observeFromTranscript(agentflow.ObserveRequest{
			SessionID: req.SessionID,
			Workspace: req.Workspace,
			MessageID: req.MessageID,
		}); disk.State == agentflow.ObserveEnded {
			return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
		}
		return agentflow.InterruptResult{}, uncertain("interrupt", "未找到运行中的 Claude Code 会话")
	}
	s.mu.Lock()
	turn := s.turns[req.MessageID]
	if turn == nil {
		s.mu.Unlock()
		return agentflow.InterruptResult{}, rejected("interrupt", "目标 Claude Code 轮次不存在")
	}
	if turn.Ended {
		s.mu.Unlock()
		return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
	}
	if s.activeMsgID != req.MessageID {
		s.mu.Unlock()
		return agentflow.InterruptResult{}, rejected("interrupt", "目标轮次已非当前活跃轮次")
	}
	s.aborted = true
	s.mu.Unlock()

	if _, err := s.control(ctx, map[string]any{"subtype": "interrupt"}); err != nil {
		return agentflow.InterruptResult{}, uncertain("interrupt", "中断 Claude Code 会话失败："+err.Error())
	}
	return agentflow.InterruptResult{Status: agentflow.InterruptInterrupted}, nil
}

// Current 返回指定 Claude Code 受管会话当前活跃轮次的来源事实，供本机 IPC 回连和反馈校验。
func (d *Driver) Current(_ context.Context, sessionID, workspace string) (agentflow.LocalSource, error) {
	d.mu.Lock()
	s := d.sessions[sessionID]
	d.mu.Unlock()
	if s == nil {
		return agentflow.LocalSource{}, fmt.Errorf("未找到活跃的 Claude Code 受管会话")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !agentflow.SameWorkspace(s.workspace, workspace) {
		return agentflow.LocalSource{}, fmt.Errorf("Claude Code 会话工作区不匹配")
	}
	turn := s.turns[s.activeMsgID]
	if turn == nil {
		return agentflow.LocalSource{}, fmt.Errorf("Claude Code 会话当前没有活跃轮次")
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

type transcriptEntry struct {
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"`
	UUID              string          `json:"uuid"`
	CWD               string          `json:"cwd"`
	SessionID         string          `json:"sessionId"`
	IsSidechain       bool            `json:"isSidechain"`
	IsMeta            bool            `json:"isMeta"`
	IsAPIErrorMessage bool            `json:"isApiErrorMessage"`
	RequestedModel    string          `json:"requestedModel"`
	Effort            string          `json:"effort"`
	PerTurnEffort     string          `json:"perTurnEffort"`
	Outcome           string          `json:"outcome"`
	Message           json.RawMessage `json:"message"`
}

func (d *Driver) findTranscriptFile(sessionID string) string {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) || strings.Contains(sessionID, "..") {
		return ""
	}
	projectsDir := filepath.Join(d.configDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	target := sessionID + ".jsonl"
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(projectsDir, entry.Name(), target)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func readTranscriptEntries(path string) ([]transcriptEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var list []transcriptEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item transcriptEntry
		if json.Unmarshal([]byte(line), &item) == nil {
			list = append(list, item)
		}
	}
	return list, scanner.Err()
}

func isToolResultUser(msg json.RawMessage) bool {
	if len(msg) == 0 {
		return false
	}
	var payload struct {
		Content []struct {
			Type string `json:"type"`
		} `json:"content"`
	}
	if json.Unmarshal(msg, &payload) != nil || len(payload.Content) == 0 {
		return false
	}
	for _, block := range payload.Content {
		if block.Type == "tool_result" {
			return true
		}
	}
	return false
}

func isInterruptNoticeUser(msg json.RawMessage) bool {
	if len(msg) == 0 {
		return false
	}
	var payload struct {
		Content any `json:"content"`
	}
	if json.Unmarshal(msg, &payload) != nil {
		return false
	}
	if text, ok := payload.Content.(string); ok {
		return strings.Contains(text, "[Request interrupted by user")
	}
	return false
}

func (d *Driver) observeConfigFromTranscript(req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	path := d.findTranscriptFile(req.SessionID)
	if path == "" {
		return agentflow.ObserveResult{}, errors.New("未找到 Claude Code 会话记录")
	}
	entries, err := readTranscriptEntries(path)
	if err != nil {
		return agentflow.ObserveResult{}, err
	}
	var model, level string
	var matchedWorkspace bool
	for _, item := range entries {
		if item.CWD != "" {
			if !agentflow.SameWorkspace(item.CWD, req.Workspace) {
				return agentflow.ObserveResult{}, errors.New("Claude Code 会话工作区不匹配")
			}
			matchedWorkspace = true
		}
		if item.Type == "assistant" && !item.IsSidechain {
			if m := assistantModel(item); m != "" {
				model = qualifyModel(m)
			}
			if e := firstNonEmpty(item.PerTurnEffort, item.Effort); e != "" {
				level = e
			}
		}
	}
	if !matchedWorkspace || model == "" {
		return agentflow.ObserveResult{}, errors.New("无法从 Claude Code 会话记录确认模型配置")
	}
	if level == "" {
		level = agentflow.DefaultThinkingLevel
	}
	return agentflow.ObserveResult{State: agentflow.ObserveConfig, Model: model, ThinkingLevel: level}, nil
}

// observeFromTranscript 在网关重启或子进程已退出后只读核对磁盘会话日志，不重启会话也不篡改历史。
func (d *Driver) observeFromTranscript(req agentflow.ObserveRequest) agentflow.ObserveResult {
	path := d.findTranscriptFile(req.SessionID)
	if path == "" {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "未找到 Claude Code 会话记录，请核对原生会话"}
	}
	entries, err := readTranscriptEntries(path)
	if err != nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "读取 Claude Code 会话记录失败：" + err.Error()}
	}
	wireID := messageUUID(req.MessageID)
	startIdx := -1
	for i, item := range entries {
		if item.IsSidechain {
			continue
		}
		if item.Type == "user" && (item.UUID == req.MessageID || item.UUID == wireID) {
			if item.CWD != "" && !agentflow.SameWorkspace(item.CWD, req.Workspace) {
				return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "Claude Code 会话工作区不匹配"}
			}
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "未在 Claude Code 会话记录中找到目标消息"}
	}
	var model, level, endUUID string
	var ended, interrupted, failed bool
	for _, item := range entries[startIdx+1:] {
		if item.IsSidechain {
			continue
		}
		if item.Type == "user" && !item.IsMeta && !isToolResultUser(item.Message) {
			if isInterruptNoticeUser(item.Message) {
				interrupted = true
				continue
			}
			break
		}
		if item.Type == "assistant" {
			if m := assistantModel(item); m != "" {
				model = qualifyModel(m)
			}
			if e := firstNonEmpty(item.PerTurnEffort, item.Effort); e != "" {
				level = e
			}
			if item.IsAPIErrorMessage {
				failed = true
			}
		}
		if item.Type == "system" && item.Subtype == "turn_duration" {
			ended = true
			endUUID = item.UUID
			switch item.Outcome {
			case agentflow.OutcomeInterrupted:
				interrupted = true
			case agentflow.OutcomeFailed:
				failed = true
			}
			break
		}
	}
	if level == "" {
		level = agentflow.DefaultThinkingLevel
	}
	res := agentflow.ObserveResult{
		Delivered:     true,
		Model:         model,
		ThinkingLevel: level,
	}
	if !ended {
		res.State = agentflow.ObserveUnknown
		res.Reason = "Claude Code 会话记录中缺少目标轮次的结束边界"
		return res
	}
	res.State = agentflow.ObserveEnded
	res.EndIdle = "claude-idle-" + firstNonEmpty(endUUID, req.MessageID)
	switch {
	case interrupted:
		res.EndOutcome = agentflow.OutcomeInterrupted
	case failed:
		res.EndOutcome = agentflow.OutcomeFailed
	default:
		res.EndOutcome = agentflow.OutcomeSucceeded
	}
	return res
}

func transcriptMatchesWorkspace(path, workspace string) bool {
	entries, err := readTranscriptEntries(path)
	if err != nil {
		return false
	}
	for _, item := range entries {
		if item.CWD != "" {
			return agentflow.SameWorkspace(item.CWD, workspace)
		}
	}
	return true
}

func assistantModel(item transcriptEntry) string {
	var payload struct {
		Model string `json:"model"`
	}
	if len(item.Message) > 0 && json.Unmarshal(item.Message, &payload) == nil && strings.TrimSpace(payload.Model) != "" {
		return strings.TrimSpace(payload.Model)
	}
	return strings.TrimSpace(item.RequestedModel)
}
