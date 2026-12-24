package agentflow

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"testing"
)

func TestModelCapability_UnknownIsNotExplicitlyUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name    string
		levels  []string
		wantErr bool
	}{
		{name: "静态未知"},
		{name: "明确不支持", levels: []string{}, wantErr: true},
		{name: "支持 high", levels: []string{"high"}},
		{name: "只有 off", levels: []string{"off"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := InstalledAgent{Models: []AgentModelOption{{ID: "example/chat", ThinkingLevels: tc.levels}}}
			if err := checkModelCapability("example/chat", "high", agent); (err != nil) != tc.wantErr {
				t.Fatalf("能力判定错误：%v", err)
			}
		})
	}
}

func TestConnect_RegistrationOnlyWaitsForNativeEnd(t *testing.T) {
	f := newFlowFixture(t)
	proposal := &nativeProposal{Version: PlanVersion, RegistrationOnly: true, Sessions: []string{"review"}, Tasks: []nativeTask{
		{ID: "register", Session: "origin", Input: "登记计划"},
		{ID: "audit", Session: "review", Input: "只读分析", ThinkingLevel: "high", Needs: []string{"register"}},
	}}
	source := f.native(t, proposal)
	body := connectRequest{ID: rand.Text(), Title: "分析", Plan: proposal}
	req := localEnvelope{Version: LocalProtocol, Action: "connect", Body: streamJSON(t, body)}
	receipt, err := f.HandleLocal(t.Context(), source, streamJSON(t, req))
	if err != nil || !receipt.RegistrationOnly {
		t.Fatalf("登记未确认：%+v，%v", receipt, err)
	}
	req.Lookup = true
	if got, _, err := f.LookupRegistration(t.Context(), source.Client, source.SessionID, source.Workspace, streamJSON(t, req)); err != nil || got != receipt {
		t.Fatalf("只读回执未保留登记模式：%+v，%v", got, err)
	}
	run := f.advance(t, receipt.RunID)
	if step := run.Execution.step("register"); step.Delivery == "" || !step.InFlight || step.Status == RunStatusCompleted {
		t.Fatalf("未保存首项交付或提前放行：%+v", step)
	}
	f.counts(t, 0, 0, 0)
	run = f.end(t, run, "register", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	if f.driver.creates[0].Model != "" || f.driver.sends[0].Model != "provider/first" || f.driver.sends[0].ThinkingLevel != "high" || run.Execution.sessionSpec("review").Model != "" {
		t.Fatal("请求策略与实际派发配置混淆")
	}
	proposal.RegistrationOnly = false
	if _, err := compileNativePlan(t.Context(), source, "分析", "turn", proposal); !errors.Is(err, ErrInvalid) {
		t.Fatal("未核对用户提供的登记模式")
	}
}

func TestCreate_DefaultsArePinnedBeforeRetry(t *testing.T) {
	f := newFlowFixture(t)
	f.input.Graph.Nodes[1].ThinkingLevel = "default"
	f.driver.onCreate = func(req CreateSessionRequest) (SessionIdentity, error) {
		return SessionIdentity{SessionID: "ses_pinned", Model: "provider/second", ThinkingLevel: "medium"}, nil
	}
	f.driver.onSend = func(SendRequest) (SendReceipt, error) {
		return SendReceipt{}, &DriverError{Kind: DriverRejected, Reason: "未入队"}
	}
	f.driver.onObserve = func(ObserveRequest) (ObserveResult, error) {
		return ObserveResult{State: ObserveConfig, Model: "provider/manual", ThinkingLevel: "low"}, nil
	}
	run := f.start(t)
	f.driver.onSend = nil
	f.driver.onObserve = nil
	f.controlRun(t, run, "resume", "task-1")
	f.counts(t, 1, 2, 0)
	for _, sent := range f.driver.sends {
		if sent.Model != "provider/second" || sent.ThinkingLevel != "medium" || sent.KeepModel {
			t.Fatalf("未投递的首项重试重新选择了配置：%+v", sent)
		}
	}
}

func TestCreate_ExplicitLevelMismatchNeverSends(t *testing.T) {
	f := newFlowFixture(t)
	f.driver.onCreate = func(CreateSessionRequest) (SessionIdentity, error) {
		return SessionIdentity{SessionID: "ses_wrong", Model: "provider/first", ThinkingLevel: "low"}, nil
	}
	run := f.start(t)
	f.counts(t, 1, 0, 0)
	if step := run.Execution.step("task-1"); step.SessionID != "ses_wrong" || step.Sent || step.ThinkingLevel != "high" {
		t.Fatalf("创建事实丢失或请求被替换：%+v", step)
	}
}

func TestSend_ConfigurationMismatchCannotReleaseDownstream(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("audit", "agent-2", "task-1")
	f.driver.onSend = func(req SendRequest) (SendReceipt, error) {
		return SendReceipt{Queued: true, MessageID: req.MessageID, Model: "provider/first", ThinkingLevel: "low"}, nil
	}
	run := f.start(t)
	source, feedback := feedbackFor(run, "task-1", FeedbackFinish, "已完成")
	if _, err := f.feedback(t.Context(), source, feedback); !errors.Is(err, ErrConflict) {
		t.Fatalf("配置不符后仍接收成功交付：%v", err)
	}
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	if run.Execution.step("task-1").Status != RunStatusFailed || run.Execution.step("audit").Status != "blocked" {
		t.Fatal("原生结束覆盖了入队配置不符的失败事实")
	}
}

func TestResume_LevelOnlyDoesNotRestoreHistoricalModel(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	run = f.report(t, run, "task-1", FeedbackDecision, "是否继续？")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.driver.onSend = func(req SendRequest) (SendReceipt, error) {
		if req.Model != "" || req.KeepModel || req.ThinkingLevel != "medium" {
			t.Errorf("只指定等级却指定了旧模型：%+v", req)
		}
		return SendReceipt{Queued: true, MessageID: req.MessageID, Model: "provider/manual", ThinkingLevel: "medium"}, nil
	}
	cmd := command(run, "resume", "task-1")
	cmd.Input, cmd.ThinkingLevel = "继续", "medium"
	run = f.submit(t, run, cmd)
	f.counts(t, 1, 2, 0)
	if step := run.Execution.step("task-1"); !step.Sent || step.Model != "provider/manual" || step.ThinkingLevel != "medium" {
		t.Fatalf("未保存投递时的实际配置：%+v", step)
	}
}

func TestSchedule_LaterTaskChecksLevelAgainstCurrentModel(t *testing.T) {
	f := newFlowFixture(t)
	f.input.Graph.Nodes[1].Model = "provider/first"
	f.agents[0].Models[0].ThinkingLevels = []string{"high"}
	f.addTask("audit", "agent-1", "task-1")
	f.input.Graph.Nodes[len(f.input.Graph.Nodes)-1].ThinkingLevel = "medium"
	run := f.start(t)
	f.driver.onSend = func(req SendRequest) (SendReceipt, error) {
		if req.Model != "" || req.KeepModel || req.ThinkingLevel != "medium" {
			t.Errorf("后续只指定等级的任务恢复了历史模型：%+v", req)
		}
		// 在入队回执前回连，实际配置仍须由迟到的匹配回执补齐。
		source := nativeInput{Client: req.Client, Scope: f.driver.Scope(), Workspace: req.Workspace,
			SessionID: req.SessionID, MessageID: req.MessageID, PreviousIdle: req.PreviousIdle,
			Prompt: req.Prompt, Model: "provider/manual", ThinkingLevel: "medium"}
		if _, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text()}); err != nil {
			t.Errorf("回连失败：%v", err)
		}
		return SendReceipt{Queued: true, MessageID: req.MessageID, Model: "provider/manual", ThinkingLevel: "medium"}, nil
	}
	run = f.report(t, run, "task-1", FeedbackFinish, "首项完成")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 2, 0)
	if step := run.Execution.step("audit"); step.Model != "provider/manual" || step.ThinkingLevel != "medium" || !step.Sent {
		t.Fatalf("回连先到时丢失了入队实际配置：%+v", step)
	}
}

func TestCapabilities_ReadOnlyRequiredClientsOnce(t *testing.T) {
	var loaded []string
	source := LocalSource{Client: "opencode", Capabilities: InstalledAgent{ID: "opencode", Managed: true, Installed: true},
		LoadCapabilities: func(_ context.Context, client string, models bool) (InstalledAgent, error) {
			if models {
				t.Fatal("默认模型不应读取静态目录")
			}
			loaded = append(loaded, client)
			return InstalledAgent{ID: client, Models: []AgentModelOption{}}, nil
		}}
	if err := source.loadTaskCapabilities(t.Context(), []nativeTask{{Session: "origin"}, {Client: "pi"}, {Client: "pi"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded, []string{"pi"}) {
		t.Fatalf("探测了无关客户端或重复加载：%v", loaded)
	}
}
