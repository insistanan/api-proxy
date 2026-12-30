package agentflow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func localWire(t *testing.T, action string, body any, lookup bool) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version": LocalProtocol, "action": action, "body": body, "lookup": lookup})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func shortRelay(t *testing.T) (*flowFixture, LocalSource, connectRequest) {
	f := newFlowFixture(t)
	f.driver.client = "opencode"
	f.agents[0].ID = "opencode"
	source := f.native(t, nil)
	source.Policy.NaturalRelay = true
	source.Prompt = "交给 OpenCode 用 provider/second 实施，等级 high，回来验收。不提交。" + strings.Repeat("历史背景", 3000)
	body := connectRequest{ID: rand.Text(), Title: "接力", Handoff: &handoff{Brief: "修复筛选，不提交。", Model: "provider/second", ThinkingLevel: "high", ReturnToOrigin: true}}
	return f, source, body
}

func TestHandoff_RegistrationLookupAndNativeEnd(t *testing.T) {
	f, src, req := shortRelay(t)
	req.Handoff.RegistrationOnly = true
	ctx := t.Context()
	raw := localWire(t, "connect", req, false)
	r, err := f.HandleLocal(ctx, src, raw)
	if err != nil || !r.RegistrationOnly {
		t.Fatalf("登记：%+v %v", r, err)
	}
	run := f.advance(t, r.RunID)
	f.counts(t, 0, 0, 0)
	p := nativeProposal{Version: PlanVersion, RegistrationOnly: true, Sessions: []string{"worker"}, Tasks: []nativeTask{
		{ID: "start", Session: "origin", Input: "登记"},
		{ID: "work", Session: "worker", Client: "opencode", Input: req.Handoff.Brief, Model: "provider/second", ThinkingLevel: "high", Needs: []string{"start"}},
		{ID: "review", Session: "origin", Input: "验收", Needs: []string{"work"}},
	}}
	expected, err := compileNativePlan(ctx, src, req.Title, r.Turn, &p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run.Execution.Plan.Sessions, expected.Plan.Sessions) || len(run.Execution.Steps) != 3 {
		t.Fatal("会话或任务数不同")
	}
	for i, step := range run.Execution.Steps {
		want := expected.Steps[i]
		if step.NodeID != want.NodeID || step.SessionKey != want.SessionKey || step.Model != want.Model || step.ThinkingLevel != want.ThinkingLevel || !reflect.DeepEqual(step.Needs, want.Needs) {
			t.Fatalf("与显式计划不符: %+v", step)
		}
	}
	if again, err := f.HandleLocal(ctx, src, raw); err != nil || again != r {
		t.Fatalf("重复登记：%v", err)
	}
	lookup := localWire(t, "connect", req, true)
	if got, _, err := f.LookupRegistration(ctx, src.Client, src.SessionID, src.Workspace, lookup); err != nil || got != r {
		t.Fatalf("查回执：%+v %v", got, err)
	}
	req.Handoff.ReturnToOrigin = false
	if _, err := f.HandleLocal(ctx, src, localWire(t, "connect", req, false)); !errors.Is(err, ErrConflict) {
		t.Fatalf("同号改计划：%v", err)
	}
	run = f.end(t, run, "start", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	if !strings.Contains(f.driver.sends[0].Prompt, "source=start") || strings.Contains(f.driver.sends[0].Prompt, "历史背景") {
		t.Fatal("短提示缺少来源或包含旧正文")
	}
	if _, err := f.HandleLocal(ctx, src, raw); err != nil {
		t.Fatal(err)
	}
	f.counts(t, 1, 1, 0)
}

func TestHandoff_RejectUntrustedPlan(t *testing.T) {
	f, src, req := shortRelay(t)
	for _, change := range []func(*LocalSource, *connectRequest){
		func(s *LocalSource, _ *connectRequest) { s.Prompt = "介绍 OpenCode provider/second high" },
		func(s *LocalSource, _ *connectRequest) {
			s.Prompt = "交给 OpenCode 用 provider/second high 实施，不用回来验收"
		},
		func(s *LocalSource, _ *connectRequest) { s.Prompt = "不要交给 OpenCode provider/second high" },
		func(s *LocalSource, r *connectRequest) {
			s.Prompt = "先分析，等我确认后交给 OpenCode 用 provider/second high 实施，回来验收"
			r.Handoff.RegistrationOnly = true
		},
		func(s *LocalSource, _ *connectRequest) { s.Policy.NaturalRelay = false },
		func(s *LocalSource, _ *connectRequest) { s.MessageID = managedMessagePrefix + "managed" },
		func(_ *LocalSource, r *connectRequest) { r.Plan = relayPlan() },
		func(_ *LocalSource, r *connectRequest) { r.RunID = "other" },
		func(_ *LocalSource, r *connectRequest) { r.Handoff.Brief = " " },
		func(_ *LocalSource, r *connectRequest) { r.Handoff.Brief = strings.Repeat("字", 1201) },
		func(_ *LocalSource, r *connectRequest) { r.Handoff.ThinkingLevel = "low" },
		func(_ *LocalSource, r *connectRequest) { r.Handoff.Client = "pi" },
	} {
		s, r, h := src, req, *req.Handoff
		r.Handoff = &h
		change(&s, &r)
		if _, err := f.HandleLocal(t.Context(), s, localWire(t, "connect", r, false)); err == nil {
			t.Fatalf("接受了无效提案 %+v", r)
		}
	}
	f.counts(t, 0, 0, 0)
}

// 隔离的原生读取器：调度、登记、投递、交付、边界与历史请求均走正式实现。
type historyFixture struct {
	*recordingDriver
	calls  []HistoryBoundary
	revoke func()
}

func (d *historyFixture) ReadHistory(_ context.Context, b HistoryBoundary, visit func(string, string) bool) error {
	d.calls = append(d.calls, b)
	if d.revoke != nil {
		d.revoke()
	}
	if visit("user", "原话一") && visit("assistant", "关键.*决定") {
		visit("user", "原话二")
	}
	return nil
}

func registerSent(t *testing.T, f *flowFixture, send SendRequest) LocalSource {
	t.Helper()
	src := LocalSource{Client: send.Client, SessionID: send.SessionID, MessageID: send.MessageID, PreviousIdle: send.PreviousIdle, Workspace: send.Workspace, Prompt: send.Prompt, Scope: f.driver.scope}
	r, err := f.HandleLocal(t.Context(), src, localWire(t, "connect", connectRequest{ID: rand.Text(), Title: "执行"}, false))
	if err != nil || r.Turn != send.TurnID {
		t.Fatalf("登记受管轮次：%+v %v", r, err)
	}
	return src
}

func TestHandoff_CrossClientDeliveryOnly(t *testing.T) {
	for _, client := range []string{"codex", "pi", "claude"} {
		t.Run(client, func(t *testing.T) {
			f, src, req := shortRelay(t)
			src.Prompt = "交给 " + client + " 修复，最后回来验收"
			src.ClientCapabilities = map[string]InstalledAgent{client: {ID: client, Installed: true, Managed: true}}
			req.Handoff = &handoff{Brief: "修复，不编译", Client: client, RegistrationOnly: true, ReturnToOrigin: true}
			other := &recordingDriver{client: client, scope: "other-scope"}
			d := &historyFixture{recordingDriver: f.driver}
			f.resolve = func(_ context.Context, c string) (AgentDriver, error) {
				if c == client {
					return other, nil
				}
				return d, nil
			}
			f.SetHistoryPolicy(func() bool { return true })
			ctx := t.Context()
			r, err := f.HandleLocal(ctx, src, localWire(t, "connect", req, false))
			if err != nil {
				t.Fatal(err)
			}
			run := f.end(t, f.advance(t, r.RunID), "start", OutcomeSucceeded)
			if len(other.sends) != 1 {
				t.Fatalf("未发送：%+v", run.Execution.Steps)
			}
			send := other.sends[0]
			worker := LocalSource{Client: client, SessionID: send.SessionID, MessageID: send.MessageID, PreviousIdle: send.PreviousIdle, Workspace: send.Workspace, Prompt: send.Prompt, Scope: other.scope}
			q := historyRequest{RunID: run.ID, Turn: send.TurnID, Source: "start", Mode: "users"}
			if _, err := f.HandleLocal(ctx, worker, localWire(t, "history", q, false)); err == nil {
				t.Fatal("未登记即读取")
			}
			if _, err := f.HandleLocal(ctx, worker, localWire(t, "connect", connectRequest{ID: rand.Text(), Title: "实施"}, false)); err != nil {
				t.Fatal(err)
			}
			if got, err := f.HandleLocal(ctx, worker, localWire(t, "history", q, false)); err != nil || len(got.History.Items) != 2 {
				t.Fatalf("跨端原话：%v", err)
			}
			run = f.report(t, run, "work", FeedbackFinish, "成果")
			other.onObserve = func(ObserveRequest) (ObserveResult, error) {
				return ObserveResult{State: ObserveEnded, Delivered: true, EndOutcome: OutcomeSucceeded, EndIdle: "msg_end"}, nil
			}
			run = f.end(t, run, "work", OutcomeSucceeded)
			if len(f.driver.sends) != 1 {
				t.Fatalf("未回原会话 %+v", run.Execution.Steps)
			}
			reviewer := registerSent(t, f, f.driver.sends[0])
			q.Source, q.Turn = "work", f.driver.sends[0].TurnID
			if _, err := f.HandleLocal(ctx, reviewer, localWire(t, "history", q, false)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("虚构原生历史：%v", err)
			}
			q.Mode = "delivery"
			if got, err := f.HandleLocal(ctx, reviewer, localWire(t, "history", q, false)); err != nil || got.History.Items[0].Text != "成果" {
				t.Fatalf("未交付：%v", err)
			}
		})
	}
}

func TestHandoff_ReadOnlyHistoryAndReturnReview(t *testing.T) {
	f, src, req := shortRelay(t)
	d := &historyFixture{recordingDriver: f.driver}
	f.resolve = func(context.Context, string) (AgentDriver, error) { return d, nil }
	enabled := false
	f.SetHistoryPolicy(func() bool { return enabled })
	ctx := t.Context()
	r, err := f.HandleLocal(ctx, src, localWire(t, "connect", req, false))
	if err != nil {
		t.Fatal(err)
	}
	run := f.advance(t, r.RunID)
	if run.Execution.Steps[0].Delivery != "" {
		t.Fatal("跳过分析")
	}
	long := strings.Repeat("测🔎试", 5500)
	run = f.report(t, run, "start", FeedbackFinish, long)
	f.counts(t, 0, 0, 0)
	run = f.end(t, run, "start", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	send := d.sends[0]
	if len(send.Prompt) > 3000 || !strings.Contains(send.Prompt, req.Handoff.Brief) || len(d.calls) != 0 {
		t.Fatal("未按需交接")
	}
	worker := registerSent(t, f, send)
	run = f.read(t, run.ID)
	q := historyRequest{RunID: run.ID, Turn: send.TurnID, Source: "start", Mode: "users", Limit: 1}
	read := func(s LocalSource, query historyRequest) *HistoryPage {
		t.Helper()
		got, err := f.HandleLocal(ctx, s, localWire(t, "history", query, false))
		if err != nil || got.History == nil || got.EventID != "" || got.Status != "history" {
			t.Fatalf("读取 %s：%+v %v", query.Mode, got, err)
		}
		return got.History
	}
	deny := func(s LocalSource, query any) {
		t.Helper()
		got, err := f.HandleLocal(ctx, s, localWire(t, "history", query, false))
		if err == nil || got.History != nil {
			t.Fatalf("越权读取 %+v", query)
		}
	}
	deny(worker, q)
	q.Mode = "delivery"
	var all strings.Builder
	for range 10 {
		page := read(worker, q)
		if len(page.Items) != 1 || !utf8.ValidString(page.Items[0].Text) || len(page.Items[0].Text) > 12<<10 {
			t.Fatal("交付分页无效")
		}
		all.WriteString(page.Items[0].Text)
		if page.Done {
			break
		}
		q.Cursor = *page.Cursor
	}
	if all.String() != long || len(d.calls) != 0 {
		t.Fatal("直接交付不完整或触发历史读取")
	}
	q.Cursor = HistoryCursor{}
	for _, change := range []func(*LocalSource, *historyRequest){
		func(s *LocalSource, _ *historyRequest) { s.Scope = "other" }, func(s *LocalSource, _ *historyRequest) { s.Workspace = t.TempDir() },
		func(s *LocalSource, _ *historyRequest) { s.SessionID = "other" }, func(s *LocalSource, _ *historyRequest) { s.MessageID = "other" },
		func(_ *LocalSource, q *historyRequest) { q.RunID = "other" }, func(_ *LocalSource, q *historyRequest) { q.Turn = r.Turn },
		func(_ *LocalSource, q *historyRequest) { q.Source = "work" }, func(_ *LocalSource, q *historyRequest) { q.Limit = -1 },
		func(_ *LocalSource, q *historyRequest) { q.Cursor.Offset = 1 }, func(_ *LocalSource, q *historyRequest) { q.Limit = 21 },
	} {
		s, b := worker, q
		change(&s, &b)
		deny(s, b)
	}
	deny(worker, map[string]any{"runId": q.RunID, "turn": q.Turn, "mode": "page", "source": "start", "path": "unknown"})
	enabled = true
	q.Mode = "users"
	first := read(worker, q)
	if first.Done || first.Items[0].Text != "原话一" || d.calls[0].MessageID != src.MessageID || d.calls[0].EndIdle != "" {
		t.Fatal("原会话上界或分页错误")
	}
	q.Cursor = *first.Cursor
	if p := read(worker, q); !p.Done || p.Items[0].Text != "原话二" {
		t.Fatal("用户原话续读错误")
	}
	q.Cursor = HistoryCursor{}
	q.Mode, q.Keyword = "search", ".*"
	if p := read(worker, q); !p.Done || p.Items[0].Role != "assistant" || p.Items[0].Position != 1 {
		t.Fatal("未按字面检索")
	}
	q.Keyword = "无匹配"
	if p := read(worker, q); !p.Done || len(p.Items) != 0 {
		t.Fatal("无匹配错误")
	}
	q.Mode, q.Keyword = "page", ""
	d.revoke = func() { enabled = false }
	deny(worker, q)
	d.revoke = nil
	enabled = true
	if after := f.read(t, run.ID); after.Revision != run.Revision || after.EventCount != run.EventCount || after.Execution.PlanRevision != run.Execution.PlanRevision {
		t.Fatal("查询修改了运行")
	}
	run = f.report(t, run, "work", FeedbackFinish, "已恢复目录，证据见改动")
	run = f.end(t, run, "work", OutcomeSucceeded)
	f.counts(t, 1, 2, 0)
	deny(worker, q)
	review := d.sends[1]
	if review.SessionID != src.SessionID || !strings.Contains(review.Prompt, "已恢复目录") || !strings.Contains(review.Prompt, req.Handoff.Brief) {
		t.Fatal("验收缺少目标或实施依据")
	}
	reviewer := registerSent(t, f, review)
	q.Turn = review.TurnID
	deny(reviewer, q)
	q.Source = "work"
	read(reviewer, q)
	last := d.calls[len(d.calls)-1]
	if last.MessageID != send.MessageID || last.EndIdle != "end-"+send.TurnID || last.SessionID != send.SessionID {
		t.Fatal("实施上界错误")
	}
	run = f.report(t, run, "review", FeedbackFinish, "核实完成")
	run = f.end(t, run, "review", OutcomeSucceeded)
	if run.Status != RunStatusCompleted {
		t.Fatal(run.Status)
	}
	deny(reviewer, q)
}
