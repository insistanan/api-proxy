package agentflow

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"testing"
)

func TestDriver_ScopeAndSkillAreIndependent(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	f.gate = func(context.Context, string) error { return errors.New("技能已移除") }
	run = f.controlRun(t, run, "check", "task-1")
	if got := f.driver.observes[len(f.driver.observes)-1]; !got.InspectOnly || got.MessageID != f.driver.sends[0].MessageID {
		t.Fatalf("未按目标只读核对：%+v", got)
	}
	run = f.controlRun(t, run, "pause", "task-1")
	f.counts(t, 1, 1, 1)
	run = f.end(t, run, "task-1", OutcomeInterrupted)
	run = f.controlRun(t, run, "resume", "task-1")
	f.counts(t, 1, 1, 1)
	if run.Execution.Steps[0].Phase != TurnUnsent {
		t.Fatal("技能不可用仍尝试发送")
	}
	if _, err := f.Store.driver(t.Context(), f.driver.ID(), "different"); err == nil {
		t.Fatal("允许对不同实例发起操作")
	}
}

func TestDriver_UncertainCreateCannotBeRepeated(t *testing.T) {
	f := newFlowFixture(t)
	f.driver.onCreate = func(CreateSessionRequest) (SessionIdentity, error) {
		// 模拟客户端已创建，但本机没有收到原生会话 ID。
		return SessionIdentity{}, context.DeadlineExceeded
	}
	run := f.start(t)
	f.scheduler.ready.Store(false)
	if err := f.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	run = f.read(t, run.ID)
	step := run.Execution.Steps[0]
	if step.Status != "unknown" || !step.InFlight || slices.Contains(step.Actions, "resume") || run.CompletedAt != 0 {
		t.Fatalf("丢失创建回执后允许重发：%+v", step)
	}
	f.counts(t, 1, 0, 0)
}

func TestDriver_SendUncertaintyOnlyObservesReservedMessage(t *testing.T) {
	for _, kind := range []string{"timeout", "wrong-id", "not-queued", "executed"} {
		t.Run(kind, func(t *testing.T) {
			f := newFlowFixture(t)
			f.driver.onSend = func(req SendRequest) (SendReceipt, error) {
				switch kind {
				case "timeout":
					return SendReceipt{}, context.DeadlineExceeded
				case "executed":
					return SendReceipt{}, &DriverError{Kind: DriverFailed, Reason: "操作已执行"}
				case "not-queued":
					return SendReceipt{MessageID: req.MessageID}, nil
				default:
					return SendReceipt{Queued: true, MessageID: "wrong"}, nil
				}
			}
			f.driver.onObserve = func(ObserveRequest) (ObserveResult, error) {
				return ObserveResult{State: ObserveNotFound}, nil
			}
			run := f.start(t)
			f.counts(t, 1, 1, 0)
			if len(f.driver.observes) != 1 || f.driver.observes[0].MessageID != f.driver.sends[0].MessageID || run.Status != "unknown" {
				t.Fatalf("未核对原消息：%+v", run.Execution.Steps[0])
			}
			if _, err := f.Control(t.Context(), run.ID, command(run, "resume", "task-1")); !errors.Is(err, ErrConflict) {
				t.Fatalf("结果不明时仍允许创建新轮次：%v", err)
			}
		})
	}
}

func TestDriver_ConfirmedReconnectWinsOverLateSendRejection(t *testing.T) {
	f := newFlowFixture(t)
	var reconnectErr error
	f.driver.onSend = func(r SendRequest) (SendReceipt, error) {
		// 在 Send 返回前从真实写入入口回连，同时证明外部调用未占着单连接事务。
		source := nativeInput{Client: r.Client, Scope: f.driver.Scope(), Workspace: r.Workspace, SessionID: r.SessionID,
			MessageID: r.MessageID, Model: r.Model, ThinkingLevel: r.ThinkingLevel, Prompt: r.Prompt}
		_, reconnectErr = f.connect(t.Context(), source, connectRequest{ID: rand.Text()})
		return SendReceipt{}, &DriverError{Kind: DriverRejected, Reason: "迟到拒绝"}
	}
	run := f.start(t)
	step := run.Execution.Steps[0]
	if reconnectErr != nil || !step.Sent || step.Phase != TurnDelivered || step.MessageID != f.driver.sends[0].MessageID {
		t.Fatalf("迟到拒绝覆盖投递证据：%+v，%v", step, reconnectErr)
	}
	unknown := f.native(t, nil)
	unknown.MessageID = managedMessagePrefix + "missing"
	if _, err := f.connect(t.Context(), unknown, connectRequest{ID: rand.Text()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("找不到原消息时重新登记了受管输入：%v", err)
	}
	f.counts(t, 1, 1, 0)
}

func TestTakeoverCommand_CodexAndClaude(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	if got := takeoverCommand("codex", id); got != "codex resume "+id {
		t.Fatalf("Codex 接管命令不符：%q", got)
	}
	if got := takeoverCommand("claude", id); got != "claude --resume "+id {
		t.Fatalf("Claude Code 接管命令不符：%q", got)
	}
	if got := takeoverCommand("codex", "bad id; rm -rf /"); got != "" {
		t.Fatalf("无效 Codex 会话不应生成接管命令：%q", got)
	}
	if got := takeoverCommand("claude", "not-a-uuid"); got != "" {
		t.Fatalf("无效 Claude Code 会话不应生成接管命令：%q", got)
	}
}
