package agentflow

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestMessage_QueuedBeforeDownstreamWithAttachments(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("next", "agent-1", "task-1")
	run := f.start(t)
	image, err := f.PutImage(testImage(t))
	if err != nil {
		t.Fatal(err)
	}
	cmd := command(run, "message", "task-1")
	cmd.Input, cmd.Images = "请结合截图补充依据", []string{image}
	run = f.submit(t, run, cmd)
	f.submit(t, run, cmd)
	if !run.Execution.step("task-1").QueuedMessage {
		t.Fatal("没有保存排队消息")
	}
	if _, err := f.Control(t.Context(), run.ID, commandWithInput(run, "覆盖")); !errors.Is(err, ErrConflict) {
		t.Fatalf("覆盖了排队消息：%v", err)
	}
	run = f.report(t, run, "task-1", FeedbackFinish, "旧的阶段结果")
	f.counts(t, 1, 1, 0)
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 2, 0)
	next := f.driver.sends[1]
	if next.Prompt != cmd.Input || !slices.Equal(next.Images, cmd.Images) || next.SessionID != f.driver.sends[0].SessionID || !next.KeepModel || run.Execution.step("task-1").QueuedMessage {
		t.Fatalf("补充投递异常：%+v", next)
	}
	run = f.report(t, run, "task-1", FeedbackFinish, "最终交付")
	f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 3, 0)
	if req := f.driver.sends[2]; !strings.Contains(req.Prompt, "最终交付") || strings.Contains(req.Prompt, "旧的阶段结果") || len(req.Images) > 0 {
		t.Fatalf("上游消息泄漏或交付错误：%+v", req)
	}
}

func commandWithInput(run Run, text string) Control {
	cmd := command(run, "message", "task-1")
	cmd.Input = text
	return cmd
}

func TestMessage_DecisionMustBeAnsweredExplicitly(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	run = f.submit(t, run, commandWithInput(run, "待补充"))
	run = f.report(t, run, "task-1", FeedbackDecision, "下一步？")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	answer := command(run, "resume", "task-1")
	if _, err := f.Control(t.Context(), run.ID, answer); !errors.Is(err, ErrInvalid) {
		t.Fatalf("排队消息冒充回答：%v", err)
	}
	answer.Input = "方案二"
	f.submit(t, run, answer)
	f.counts(t, 1, 2, 0)
	if in := f.driver.sends[1].Prompt; !strings.Contains(in, "待补充") || !strings.Contains(in, "方案二") {
		t.Fatalf("漏发回答或消息：%s", in)
	}
}

func TestMessage_UnknownAndInterruptedNeverAutoSend(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	cmd := commandWithInput(run, "补充")
	cmd.Images = []string{"not-an-image"}
	if _, err := f.Control(t.Context(), run.ID, cmd); !errors.Is(err, ErrInvalid) {
		t.Fatal("无效图片被接受")
	}
	run = f.submit(t, run, commandWithInput(run, "补充"))
	run = f.observe(t, run, "task-1", ObserveResult{State: ObserveUnknown})
	f.counts(t, 1, 1, 0)
	run = f.end(t, run, "task-1", OutcomeInterrupted)
	f.counts(t, 1, 1, 0)
	if !run.Execution.step("task-1").QueuedMessage {
		t.Fatal("中断丢失补充")
	}
	f.controlRun(t, run, "resume", "task-1")
	f.counts(t, 1, 2, 0)
	if f.driver.sends[1].Prompt != "补充" {
		t.Fatal("人工恢复未携带排队内容")
	}
}
