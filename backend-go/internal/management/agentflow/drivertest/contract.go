// Package drivertest 用模拟的原生服务检查实际驱动。生产装配不依赖此包。
package drivertest

import (
	"errors"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

// Fixture 由协议用例提供。Advance 只改变模拟服务状态，Restart 重建驱动且保留服务历史。
type Fixture struct {
	Driver    agentflow.AgentDriver
	Workspace string
	Model     string
	Level     string
	ImageID   string
	Advance   func(state string)
	Restart   func() agentflow.AgentDriver
	Writes    func() (creates, sends, interrupts int)
}

// Run 核对两次发信和一次目标中断。业务反馈独立走内核的回连和重启用例。
func Run(t *testing.T, f Fixture) {
	t.Helper()
	ctx := t.Context()
	d := f.Driver
	client, scope := d.ID(), d.Scope()
	if client == "" || scope == "" {
		t.Fatal("驱动缺少客户端或实例身份")
	}
	counts := func(wantCreates, wantSends, wantStops int) {
		t.Helper()
		c, s, i := f.Writes()
		if c != wantCreates || s != wantSends || i != wantStops {
			t.Fatalf("原生创建、发送、中断次数 %d/%d/%d，期望 %d/%d/%d", c, s, i, wantCreates, wantSends, wantStops)
		}
	}
	create := agentflow.CreateSessionRequest{Client: client, RunID: "run", TurnID: "first", Workspace: f.Workspace,
		Title: "驱动契约", Model: f.Model, ThinkingLevel: f.Level}
	identity, err := d.Create(ctx, create)
	if err != nil || identity.SessionID == "" || identity.Model != f.Model || identity.ThinkingLevel != f.Level {
		t.Fatalf("创建身份或实际配置不匹配，%+v，%v", identity, err)
	}
	counts(1, 0, 0)
	req := agentflow.SendRequest{Client: client, RunID: create.RunID, TurnID: create.TurnID, Workspace: f.Workspace,
		SessionID: identity.SessionID, MessageID: "msg_apxf_first", Model: f.Model, ThinkingLevel: f.Level, Prompt: "核对输入"}
	if f.ImageID != "" {
		req.Images = []string{f.ImageID}
	}
	reject := func(r agentflow.SendRequest) {
		t.Helper()
		var failure *agentflow.DriverError
		if receipt, err := d.Send(ctx, r); !errors.As(err, &failure) || failure.Kind != agentflow.DriverRejected || receipt.Queued {
			t.Fatalf("未在投递前拒绝无效请求，%+v，%v", receipt, err)
		}
	}
	bad := req
	bad.ThinkingLevel = "unsupported"
	reject(bad)
	bad = req
	bad.Model = "missing/model"
	reject(bad)
	counts(1, 0, 0)
	send := func() agentflow.ObserveRequest {
		t.Helper()
		receipt, err := d.Send(ctx, req)
		if err != nil || !receipt.Queued || receipt.MessageID != req.MessageID {
			t.Fatalf("预留消息与回执不匹配，%+v，%v", receipt, err)
		}
		return agentflow.ObserveRequest{RunID: req.RunID, TurnID: req.TurnID, Client: client, Workspace: req.Workspace,
			SessionID: req.SessionID, MessageID: req.MessageID, PreviousIdle: req.PreviousIdle, InspectOnly: true}
	}
	observe := send()
	check := func(want string, delivered bool) agentflow.ObserveResult {
		t.Helper()
		got, err := d.Observe(ctx, observe)
		if err != nil || got.State != want || got.Delivered != delivered || got.Model != req.Model || got.ThinkingLevel != req.ThinkingLevel {
			t.Fatalf("期望状态 %s 和投递 %t，得到 %+v，%v", want, delivered, got, err)
		}
		observe.Delivered = delivered
		return got
	}
	check(agentflow.ObserveQueued, false)
	f.Advance("running")
	check(agentflow.ObserveRunning, true)
	f.Advance("succeeded")
	d = f.Restart()
	if d.ID() != client || d.Scope() != scope {
		t.Fatal("同一数据实例重建驱动后丢失身份")
	}
	end := check(agentflow.ObserveEnded, true)
	if end.EndIdle == "" || end.EndOutcome != agentflow.OutcomeSucceeded {
		t.Fatal("未恢复目标消息的结束证据")
	}
	counts(1, 1, 0)
	req.PreviousMessageID, req.PreviousIdle = req.MessageID, end.EndIdle
	req.TurnID, req.MessageID, req.Prompt, req.Images = "second", "msg_apxf_second", "继续", nil
	bad = req
	bad.PreviousIdle = "msg_stale"
	reject(bad)
	counts(1, 1, 0)
	observe = send()
	f.Advance("running")
	check(agentflow.ObserveRunning, true)
	stop := agentflow.InterruptRequest{RunID: req.RunID, TurnID: req.TurnID, Client: client, Workspace: f.Workspace,
		SessionID: req.SessionID, MessageID: req.MessageID, PreviousIdle: req.PreviousIdle, Revision: 1, Action: "stop"}
	wrong := stop
	wrong.MessageID = "msg_missing"
	if result, err := d.Interrupt(ctx, wrong); err == nil || result.Status == agentflow.InterruptInterrupted {
		t.Fatal("目标缺失时错误受理中断")
	}
	counts(1, 2, 0)
	if result, err := d.Interrupt(ctx, stop); err != nil || result.Status != agentflow.InterruptInterrupted {
		t.Fatalf("目标中断未受理，%+v，%v", result, err)
	}
	f.Advance("interrupted")
	if got := check(agentflow.ObserveEnded, true); got.EndIdle == "" || got.EndIdle == end.EndIdle || got.EndOutcome != agentflow.OutcomeInterrupted {
		t.Fatalf("中断后结束证据不符，%+v", got)
	}
	f.Advance("takeover")
	if result, err := d.Interrupt(ctx, stop); err == nil && result.Status != agentflow.InterruptAlreadyEnded {
		t.Fatal("接管后仍受理旧轮次中断")
	}
	counts(1, 2, 1)
}
