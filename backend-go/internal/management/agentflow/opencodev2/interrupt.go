package opencodev2

import (
	"context"
	"net/http"

	"insistanan/api-proxy/internal/management/agentflow"
)

// Interrupt 只处理内核已预留的控制尝试。OpenCode 的 interrupt 是会话级操作，
// 原生服务没有提供按消息编号比较并原子中断的接口。
func (d *Driver) Interrupt(ctx context.Context, r agentflow.InterruptRequest) (agentflow.InterruptResult, error) {
	var empty agentflow.InterruptResult
	if r.Client != d.ID() || !sessionID.MatchString(r.SessionID) || !messageID.MatchString(r.MessageID) ||
		r.Revision <= 0 || r.TurnID == "" || (r.Action != "pause" && r.Action != "stop") {
		return empty, agentflow.RejectedError("interrupt", "控制目标无效")
	}
	observe := agentflow.ObserveRequest{Client: r.Client, RunID: r.RunID, TurnID: r.TurnID, Workspace: r.Workspace,
		SessionID: r.SessionID, MessageID: r.MessageID, PreviousIdle: r.PreviousIdle, InspectOnly: true}
	state, err := d.Observe(ctx, observe)
	if err != nil {
		return empty, agentflow.RejectedError("interrupt", "无法确认中断目标，请核对原生会话")
	}
	switch state.State {
	case agentflow.ObserveQueued:
		return d.recall(ctx, r)
	case agentflow.ObserveEnded:
		return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
	case agentflow.ObserveRunning, agentflow.ObservePending:
		if !state.Delivered {
			return empty, agentflow.RejectedError("interrupt", "尚未确认目标输入已投递")
		}
	default:
		return empty, agentflow.RejectedError("interrupt", "目标轮次已变化或结果未知，请核对原生会话")
	}
	// 上一次观察可能跨页或正在等待权限接口，发出会话级中断前再核对最后一条输入。
	queue, err := d.inbox(ctx, r.SessionID)
	if err != nil || len(queue) != 0 {
		return empty, agentflow.RejectedError("interrupt", "原生队列已变化，已取消中断请求")
	}
	b, err := d.locate(ctx, r.SessionID, r.MessageID)
	if err != nil || b.previous.ID != r.PreviousIdle || b.changed || b.extra {
		return empty, agentflow.RejectedError("interrupt", "原生输入已变化，已取消中断请求")
	}
	if b.end.ID != "" {
		return agentflow.InterruptResult{Status: agentflow.InterruptAlreadyEnded}, nil
	}
	var response struct {
		Interrupted *bool `json:"interrupted"`
	}
	path := "/api/session/" + r.SessionID + "/interrupt?resume=false"
	if err := d.request(ctx, http.MethodPost, path, nil, &response, 4096); err != nil || response.Interrupted == nil {
		return empty, uncertain("interrupt")
	}
	if !*response.Interrupted {
		return empty, uncertain("interrupt")
	}
	return agentflow.InterruptResult{Status: agentflow.InterruptInterrupted}, nil
}

func (d *Driver) recall(ctx context.Context, r agentflow.InterruptRequest) (agentflow.InterruptResult, error) {
	var empty agentflow.InterruptResult
	path := "/api/session/" + r.SessionID
	if err := d.request(ctx, http.MethodDelete, path+"/inbox/"+r.MessageID, nil, nil, 0); err != nil {
		return empty, uncertain("recall")
	}
	// DELETE 对已离队项也返回 204。只有队列已移除、消息未投递且会话边界不变时才确认撤回。
	queue, err := d.inbox(ctx, r.SessionID)
	if err != nil || len(queue) != 0 {
		return empty, uncertain("recall")
	}
	var response struct {
		Data marker `json:"data"`
	}
	err = d.request(ctx, http.MethodGet, path+"/message/"+r.MessageID, nil, &response, 128<<20)
	if err != statusError(http.StatusNotFound) {
		return empty, uncertain("recall")
	}
	s, err := d.session(ctx, r.SessionID, r.Workspace)
	if err != nil || active(s) {
		return empty, uncertain("recall")
	}
	var latest string
	err = d.newestFirst(ctx, r.SessionID, func(m marker) (bool, error) {
		switch m.Type {
		case "model-switched", "agent-switched":
			return false, nil
		case "idle":
			latest = m.ID
			return true, nil
		default:
			return false, errHistory
		}
	})
	if err != nil || latest != r.PreviousIdle {
		return empty, uncertain("recall")
	}
	return agentflow.InterruptResult{Status: agentflow.InterruptRecalled}, nil
}
