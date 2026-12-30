package codexrpc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

type turnError struct {
	Message string          `json:"message"`
	Info    json.RawMessage `json:"codexErrorInfo"`
}

func (e *turnError) transient() bool {
	if e == nil {
		return false
	}
	switch string(e.Info) {
	case `"serverOverloaded"`, `"internalServerError"`:
		return true
	}
	var causes map[string]struct {
		Status *int `json:"httpStatusCode"`
	}
	if json.Unmarshal(e.Info, &causes) != nil || len(causes) != 1 {
		return false
	}
	for code, cause := range causes {
		switch code {
		case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected":
			return cause.Status == nil || agentflow.TransientStatus(*cause.Status)
		case "responseTooManyFailedAttempts":
			return cause.Status != nil && agentflow.TransientStatus(*cause.Status)
		}
	}
	return false
}

type historyTurn struct {
	ID     string     `json:"id"`
	Status string     `json:"status"`
	Error  *turnError `json:"error"`
	Items  []struct {
		Type     string `json:"type"`
		ClientID string `json:"clientId"`
	} `json:"items"`
}

func (d *Driver) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "turn/started":
		var n struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &n) != nil || n.ThreadID == "" || n.Turn.ID == "" {
			return
		}
		d.stateMu.Lock()
		if th := d.threads[n.ThreadID]; th != nil {
			if turn := th.findTurnLocked(n.Turn.ID); turn != nil && !turn.Ended {
				turn.Delivered = true
				if turn.TurnID == "" {
					turn.TurnID = n.Turn.ID
				}
			}
		}
		d.stateMu.Unlock()

	case "turn/completed":
		var n struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID     string     `json:"id"`
				Status string     `json:"status"`
				Error  *turnError `json:"error"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &n) != nil || n.ThreadID == "" || n.Turn.ID == "" {
			return
		}
		d.stateMu.Lock()
		if th := d.threads[n.ThreadID]; th != nil {
			if turn := th.findTurnLocked(n.Turn.ID); turn != nil && !turn.Ended {
				turn.Delivered = true
				if turn.TurnID == "" {
					turn.TurnID = n.Turn.ID
				}
				turn.Ended = true
				turn.EndIdle = codexEndIdle(turn.TurnID, turn.MessageID)
				th.LastIdle = turn.EndIdle
				turn.EndOutcome = mapTurnStatus(n.Turn.Status)
				turn.Transient = !turn.Denied && n.Turn.Error.transient()
				if turn.Denied {
					turn.Reason = "Codex 有工具请求未获批准，请核对任务执行情况"
				} else if turn.EndOutcome == agentflow.OutcomeSucceeded {
					turn.Reason = ""
				}
				if n.Turn.Error != nil && strings.TrimSpace(n.Turn.Error.Message) != "" {
					turn.Reason = strings.TrimSpace(n.Turn.Error.Message)
				}
				if th.ActiveMsgID == turn.MessageID {
					th.ActiveMsgID = ""
				}
			}
		}
		d.stateMu.Unlock()

	case "error":
		var n struct {
			ThreadID  string `json:"threadId"`
			TurnID    string `json:"turnId"`
			WillRetry bool   `json:"willRetry"`
			Error     struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(params, &n) != nil || n.ThreadID == "" || n.WillRetry {
			return
		}
		d.stateMu.Lock()
		if th := d.threads[n.ThreadID]; th != nil {
			if turn := th.findTurnLocked(n.TurnID); turn != nil && !turn.Ended && strings.TrimSpace(n.Error.Message) != "" {
				turn.Reason = strings.TrimSpace(n.Error.Message)
			}
		}
		d.stateMu.Unlock()
	}
}

func (d *Driver) Observe(ctx context.Context, req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	srv, err := d.ensureServer(ctx)
	if err != nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: err.Error()}, nil
	}
	if req.ConfigOnly {
		return d.observeConfig(ctx, srv, req)
	}
	if strings.HasPrefix(req.MessageID, originPrefix) {
		thread, err := readNativeThread(ctx, srv, req.SessionID, req.Workspace)
		if err != nil {
			return agentflow.ObserveResult{}, err
		}
		return thread.observeOrigin(req.MessageID), nil
	}
	// 先查内存跟踪状态；重启或未命中时通过只读 thread/read + thread/turns/list 对账。
	d.stateMu.Lock()
	th := d.threads[req.SessionID]
	var memTurn *turnState
	if th != nil {
		memTurn = th.Turns[req.MessageID]
	}
	d.stateMu.Unlock()

	if memTurn != nil {
		d.stateMu.Lock()
		res := agentflow.ObserveResult{
			Delivered:     memTurn.Delivered,
			Model:         memTurn.Model,
			ThinkingLevel: memTurn.ThinkingLevel,
			Reason:        memTurn.Reason,
		}
		if memTurn.Ended {
			res.State = agentflow.ObserveEnded
			res.EndOutcome = memTurn.EndOutcome
			res.Transient = memTurn.Transient
			res.EndIdle = memTurn.EndIdle
			d.stateMu.Unlock()
			return res, nil
		}
		if memTurn.Delivered {
			res.State = agentflow.ObserveRunning
			d.stateMu.Unlock()
			return res, nil
		}
		if memTurn.Queued {
			res.State = agentflow.ObserveQueued
			d.stateMu.Unlock()
			return res, nil
		}
		d.stateMu.Unlock()
	}

	return d.observeFromHistory(ctx, srv, req)
}

func (d *Driver) observeConfig(ctx context.Context, srv *appServer, req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	var resp struct {
		Thread struct {
			ID              string `json:"id"`
			CWD             string `json:"cwd"`
			Model           string `json:"model"`
			ModelProvider   string `json:"modelProvider"`
			ReasoningEffort string `json:"reasoningEffort"`
		} `json:"thread"`
	}
	if _, err := srv.call(ctx, "thread/read", map[string]any{"threadId": req.SessionID, "includeTurns": false}, &resp); err != nil {
		return agentflow.ObserveResult{}, err
	}
	if resp.Thread.ID != req.SessionID || !agentflow.SameWorkspace(resp.Thread.CWD, req.Workspace) {
		return agentflow.ObserveResult{}, errors.New("Codex 会话身份或工作区不匹配")
	}
	model := reportedModel(resp.Thread.ModelProvider, resp.Thread.Model)
	if model == "" {
		return agentflow.ObserveResult{}, errors.New("无法确认 Codex 会话模型")
	}
	return agentflow.ObserveResult{
		State:         agentflow.ObserveConfig,
		Model:         model,
		ThinkingLevel: agentflow.FirstNonEmpty(resp.Thread.ReasoningEffort, agentflow.DefaultThinkingLevel),
	}, nil
}

func (d *Driver) observeFromHistory(ctx context.Context, srv *appServer, req agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	var readResp struct {
		Thread struct {
			ID              string        `json:"id"`
			CWD             string        `json:"cwd"`
			Model           string        `json:"model"`
			ModelProvider   string        `json:"modelProvider"`
			ReasoningEffort string        `json:"reasoningEffort"`
			Turns           []historyTurn `json:"turns"`
		} `json:"thread"`
	}
	if _, err := srv.call(ctx, "thread/read", map[string]any{"threadId": req.SessionID, "includeTurns": true}, &readResp); err != nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "读取 Codex 会话历史失败：" + err.Error()}, nil
	}
	if readResp.Thread.ID != req.SessionID || !agentflow.SameWorkspace(readResp.Thread.CWD, req.Workspace) {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "Codex 会话标识或工作区不匹配"}, nil
	}
	model := reportedModel(readResp.Thread.ModelProvider, readResp.Thread.Model)
	level := strings.TrimSpace(readResp.Thread.ReasoningEffort)

	turns := readResp.Thread.Turns
	if len(turns) == 0 {
		var listResp struct {
			Data []historyTurn `json:"data"`
		}
		if _, err := srv.call(ctx, "thread/turns/list", map[string]any{
			"threadId":      req.SessionID,
			"itemsView":     "full",
			"sortDirection": "desc",
			"limit":         32,
		}, &listResp); err == nil {
			turns = listResp.Data
		}
	}

	var matched *historyTurn
	for i := range turns {
		for _, item := range turns[i].Items {
			if item.Type == "userMessage" && item.ClientID == req.MessageID {
				matched = &turns[i]
				break
			}
		}
		if matched != nil {
			break
		}
	}
	if matched == nil {
		return agentflow.ObserveResult{State: agentflow.ObserveUnknown, Reason: "未在 Codex 会话历史中找到目标消息"}, nil
	}
	res := agentflow.ObserveResult{
		Delivered:     true,
		Model:         model,
		ThinkingLevel: level,
	}
	if matched.Error != nil && strings.TrimSpace(matched.Error.Message) != "" {
		res.Reason = strings.TrimSpace(matched.Error.Message)
	}
	switch matched.Status {
	case "inProgress":
		res.State = agentflow.ObserveRunning
	case "completed", "failed", "interrupted":
		res.State = agentflow.ObserveEnded
		res.EndOutcome = mapTurnStatus(matched.Status)
		res.Transient = matched.Error.transient()
		res.EndIdle = codexEndIdle(matched.ID, req.MessageID)
	default:
		res.State = agentflow.ObserveUnknown
		res.Reason = "Codex 轮次状态未知：" + matched.Status
	}
	return res, nil
}

func (d *Driver) Interrupt(ctx context.Context, req agentflow.InterruptRequest) (agentflow.InterruptResult, error) {
	srv, err := d.ensureServer(ctx)
	if err != nil {
		return agentflow.InterruptResult{}, agentflow.UnknownError("interrupt", err.Error())
	}
	d.stateMu.Lock()
	th := d.threads[req.SessionID]
	var turn *turnState
	if th != nil {
		turn = th.Turns[req.MessageID]
	}
	d.stateMu.Unlock()

	var targetTurnID string
	if turn != nil {
		d.stateMu.Lock()
		ended := turn.Ended
		targetTurnID = turn.TurnID
		active := th.ActiveMsgID == req.MessageID
		d.stateMu.Unlock()
		if ended {
			return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
		}
		if !active {
			return agentflow.InterruptResult{}, agentflow.RejectedError("interrupt", "目标轮次已非当前活跃轮次")
		}
	} else {
		// 进程重启后从历史中核对目标轮次是否存在且仍在进行中。
		obs, turnID, found := d.findHistoryTurn(ctx, srv, req.SessionID, req.Workspace, req.MessageID)
		if !found {
			return agentflow.InterruptResult{}, agentflow.RejectedError("interrupt", "未找到目标 Codex 轮次")
		}
		if obs != "inProgress" {
			return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
		}
		targetTurnID = turnID
	}
	if targetTurnID == "" {
		return agentflow.InterruptResult{}, agentflow.RejectedError("interrupt", "Codex 轮次缺少服务端 turnId，无法执行目标中断")
	}
	gotResp, err := srv.call(ctx, "turn/interrupt", map[string]any{
		"threadId": req.SessionID,
		"turnId":   targetTurnID,
	}, nil)
	if err != nil {
		if gotResp {
			return agentflow.InterruptResult{}, agentflow.RejectedError("interrupt", "Codex 中断轮次失败："+err.Error())
		}
		return agentflow.InterruptResult{}, agentflow.UnknownError("interrupt", "Codex 中断结果未知："+err.Error())
	}
	return agentflow.InterruptResult{Status: agentflow.InterruptInterrupted}, nil
}

func (d *Driver) findHistoryTurn(ctx context.Context, srv *appServer, sessionID, workspace, messageID string) (status, turnID string, found bool) {
	var readResp struct {
		Thread struct {
			ID    string        `json:"id"`
			CWD   string        `json:"cwd"`
			Turns []historyTurn `json:"turns"`
		} `json:"thread"`
	}
	if _, err := srv.call(ctx, "thread/read", map[string]any{"threadId": sessionID, "includeTurns": true}, &readResp); err != nil {
		return "", "", false
	}
	if readResp.Thread.ID != sessionID || !agentflow.SameWorkspace(readResp.Thread.CWD, workspace) {
		return "", "", false
	}
	for _, t := range readResp.Thread.Turns {
		for _, item := range t.Items {
			if item.Type == "userMessage" && item.ClientID == messageID {
				return t.Status, t.ID, true
			}
		}
	}
	return "", "", false
}
