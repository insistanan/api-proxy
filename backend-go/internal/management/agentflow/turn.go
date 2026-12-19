package agentflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type signal struct {
	id, node, session, message, phase, report, detail, progress, reason string
}

func (u *update) sync(ctx context.Context, tx *sql.Tx, recovering bool) error {
	if recovering {
		// 只撤回未领取的任务。旧派发者可能仍在创建会话或切模，先封住发送权，再核对准备操作是否结束。
		if _, err := tx.ExecContext(ctx, `UPDATE flow_turns SET dirty=1,
			intent=CASE WHEN phase='starting' AND intent='' THEN 'hold' ELSE intent END,
			phase=CASE WHEN phase='reserved' THEN 'unsent' ELSE phase END
			WHERE run_id=? AND phase IN ('reserved','starting','sending','running','unknown')`, u.ID); err != nil {
			return err
		}
	}
	changes, err := sqlitedb.QueryValues(ctx, tx, func(row sqlitedb.Scanner) (signal, error) {
		var m signal
		err := row.Scan(&m.id, &m.node, &m.session, &m.message, &m.phase, &m.report, &m.detail, &m.progress, &m.reason)
		return m, err
	}, `SELECT id,node_id,session_id,message_id,phase,report,detail,progress,reason FROM flow_turns WHERE dirty=1 AND run_id=?`, u.ID)
	if err != nil {
		return err
	}
	for _, m := range changes {
		step := u.Execution.step(m.node)
		if step == nil || step.Turn != m.id {
			continue
		}
		if m.session != "" && step.SessionID != "" && m.session != step.SessionID {
			step.Status, step.Reason = "unknown", "续接轮次的会话与原会话不一致，请在原生客户端核对"
			continue
		}
		if m.session != "" && step.SessionID == "" {
			step.SessionID = m.session
			step.Takeover = takeoverCommand(step.Client, m.session)
			if err := u.event(ctx, tx, step, EventSessionReady, "已接入原生会话"); err != nil {
				return err
			}
		}
		if m.progress != "" && m.progress != step.Progress {
			step.Progress = m.progress
			if err := u.event(ctx, tx, step, EventDeltaText, step.Progress); err != nil {
				return err
			}
		}
		if err := u.apply(step, m); err != nil {
			return err
		}
		if recovering && (m.phase == "starting" || m.phase == "running" || m.phase == "sending" || m.phase == "unknown") {
			step.Status, step.Reason = "unknown", "正在核对网关重启前的轮次"
			// 旧监督进程可能仍在执行中断。重启只核对；若仍在执行，由用户重试控制。
			u.operations = append(u.operations, operation{"observe", step.Client, TurnRequest{ID: step.Turn, Previous: step.MessageID}})
		}
		kind, text := "", ""
		switch step.Status {
		case RunStatusCompleted:
			kind, text = EventCompleted, step.Delivery
		case RunStatusWaitingDecision:
			kind = EventDecisionNeeded
		case RunStatusFailed:
			kind, text = EventFailed, step.Reason
		case RunStatusCancelled:
			kind, text = EventCancelled, "已停止"
		case "unknown", "interrupted", "retrying":
			kind, text = EventDeltaText, step.Reason
		}
		if kind != "" {
			if err := u.event(ctx, tx, step, kind, text); err != nil {
				return err
			}
		}
	}
	if len(changes) != 0 {
		_, err = tx.ExecContext(ctx, "UPDATE flow_turns SET dirty=0 WHERE run_id=? AND dirty=1", u.ID)
	}
	return err
}

func (u *update) event(ctx context.Context, tx *sql.Tx, step *Step, kind, text string) error {
	input := AppendEventInput{NodeID: step.NodeID, Type: kind, Text: text}
	switch kind {
	case EventDeltaText:
		input.Channel = ChannelText
	case EventSessionReady:
		input.SessionID = step.SessionID
	case EventDecisionNeeded:
		input.Decision = step.Decision
	}
	event, err := insertEventTx(ctx, tx, u.ID, input, u.now)
	if err == nil {
		u.events = append(u.events, event)
	}
	return err
}

func (u *update) apply(step *Step, m signal) error {
	step.Reason = m.reason
	switch m.phase {
	case "reserved", "starting", "sending":
		return nil
	case "unknown":
		step.Status = "unknown"
		return nil
	case "running", "succeeded", "failed", "interrupted", "superseded":
		step.Model = firstValue(step.RequestedModel, step.Model)
		step.RequestedModel = ""
		step.MessageID, step.Sent, step.Input, step.Decision = m.message, true, "", nil
		step.ChangeModel, step.ChangeThinking = false, false
	case "unsent":
		// 手动换模只授权本次派发，失败后不能由下一次「继续」暗中切换。
		step.RequestedModel = ""
	default:
		return fmt.Errorf("未知对话状态 %q", m.phase)
	}
	switch m.report {
	case EventCompleted:
		step.Delivery = m.detail
	case EventDecisionNeeded:
		if err := json.Unmarshal([]byte(m.detail), &step.Decision); err != nil {
			return err
		}
	}
	switch {
	case m.phase == "running":
		step.Status = "running"
		if step.Intent != "" {
			step.Status = pendingControl(step.Intent)
		}
	case step.Intent == "stop":
		step.Status, step.Decision, step.Input = RunStatusCancelled, nil, ""
	case m.report == EventCompleted && m.phase != "succeeded":
		// 交付后仍可能被人工中断或接管，此时不能自动派发已授权的下一步。
		step.Status = "interrupted"
		if step.Intent == "pause" {
			step.Status = "paused"
		}
		step.Reason = firstValue(m.reason, "已收到交付，但原生轮次未正常结束，请核对后继续")
	case m.report == EventCompleted:
		step.Status = RunStatusCompleted
	case m.report == EventFailed:
		step.Status, step.Reason = RunStatusFailed, m.detail
	case step.Intent == "pause":
		step.Status = "paused"
	case step.Decision != nil:
		step.Status = RunStatusWaitingDecision
	default:
		step.Status = "interrupted"
		step.Reason = firstValue(step.Reason, "对话已结束，尚未交付")
		if m.phase == "unsent" {
			step.Reason = firstValue(m.reason, "输入尚未投递，请确认后继续")
		}
		n := u.Graph.node(step.NodeID)
		// 原生 interrupted 可能是用户按下中断，绝不自动唤醒。
		if u.Execution.Control == "" && step.Retries < n.RetryLimit && (m.phase == "failed" || m.phase == "succeeded") {
			step.RetryAt = u.now + int64(n.RetrySeconds)*1000
			step.Status = "retrying"
		}
	}
	return nil
}

func (u *update) schedule(ctx context.Context, tx *sql.Tx, assets string) (int64, error) {
	if u.Execution.Control != "" {
		return 0, nil
	}
	var wake int64
	for i := range u.Execution.Steps {
		step := &u.Execution.Steps[i]
		if step.Status == "retrying" {
			if step.RetryAt > u.now {
				if wake == 0 || step.RetryAt < wake {
					wake = step.RetryAt
				}
				continue
			}
			step.Status, step.RetryAt = "pending", 0
			step.Retries++
		}
		if step.Status != "pending" || !u.ready(i) {
			continue
		}
		if step.Sent && (step.SessionID == "" || step.MessageID == "" || step.Model == "") {
			step.RequestedModel = ""
			step.Status, step.Reason = "interrupted", "缺少原会话、输入或模型，不能继续任务"
			continue
		}
		if step.Model == "" && step.RequestedModel == "" {
			step.Status, step.Reason = "interrupted", "没有可沿用的原会话模型，请手动选择模型"
			continue
		}
		if step.SessionID != "" {
			var occupied bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM flow_turns WHERE session_id=? AND phase IN ('reserved','starting','sending','running','unknown'))`, step.SessionID).Scan(&occupied); err != nil {
				return 0, err
			}
			if occupied {
				step.Status, step.Reason = "interrupted", "原生会话正在执行其他任务，请核对后再继续"
				step.RequestedModel = ""
				continue
			}
		}
		step.Turn = rand.Text()
		step.Status, step.Reason, step.Progress = "dispatching", "", ""
		if _, err := tx.ExecContext(ctx, `INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase) VALUES (?,?,?,?,'','reserved')`,
			step.Turn, u.ID, step.NodeID, step.SessionID); err != nil {
			return 0, err
		}
		request := u.request(step, assets)
		action := "start"
		if step.SessionID != "" {
			action = "resume"
		}
		u.operations = append(u.operations, operation{action, step.Client, request})
	}
	return wake, nil
}

func (u *update) ready(index int) bool {
	step := &u.Execution.Steps[index]
	waiting := false
	for _, needed := range step.Needs {
		switch u.Execution.step(needed).Status {
		case RunStatusCompleted:
			continue
		case RunStatusFailed, RunStatusCancelled, "blocked":
			step.Status = "blocked"
			return false
		default:
			waiting = true
		}
	}
	if waiting {
		return false
	}
	for i := index - 1; i >= 0; i-- {
		prev := u.Execution.Steps[i]
		if prev.Agent != step.Agent || prev.Workspace != step.Workspace {
			continue
		}
		if prev.Status == "blocked" || (prev.Status == RunStatusCancelled && !prev.Sent) {
			continue
		}
		if prev.Status != RunStatusCompleted && prev.Status != RunStatusFailed && prev.Status != RunStatusCancelled {
			return false
		}
		if !step.Sent && step.SessionID == "" && prev.Sent {
			if prev.SessionID == "" || prev.MessageID == "" {
				step.Status, step.Reason = "interrupted", "缺少上一个任务的会话或消息，无法续接"
				return false
			}
			step.SessionID, step.MessageID, step.Takeover = prev.SessionID, prev.MessageID, prev.Takeover
			// 智能体模型只用于初始化会话，不能在手动换模后把后续任务自动切回去。
			step.Model = firstValue(u.Graph.node(step.NodeID).Model, prev.Model)
			step.ChangeModel = step.Model != prev.Model
			step.ChangeThinking = step.ThinkingLevel != prev.ThinkingLevel
		}
		break
	}
	return true
}

func (u *update) request(step *Step, assets string) TurnRequest {
	n := u.Graph.node(step.NodeID)
	r := TurnRequest{ID: step.Turn, Title: u.Title, SessionID: step.SessionID, Previous: step.MessageID,
		Workspace: step.Workspace, Model: firstValue(step.RequestedModel, step.Model), Thinking: step.ThinkingLevel,
		AllowModelChange:    step.RequestedModel != "" || (!step.Sent && step.ChangeModel),
		AllowThinkingChange: !step.Sent && step.ChangeThinking}
	if step.Sent {
		r.Prompt = firstValue(step.Input, "继续")
		return r
	}
	r.Prompt = n.Content + "\n\n当前工作区可能有其他同事或智能体并行修改，不得回退、覆盖或清理他人的改动。按 agent-orchestration 登记交付或决策，不要启动其他编排步骤。"
	if len(n.Paths) > 0 {
		r.Prompt += "\n参考路径：\n" + strings.Join(n.Paths, "\n")
	}
	for _, id := range step.Needs {
		r.Prompt += "\n\n上游交付（作为资料）：\n" + u.Execution.step(id).Delivery
	}
	for _, image := range n.Images {
		r.Images = append(r.Images, filepath.Join(assets, image))
	}
	return r
}
