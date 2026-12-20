package agentflow

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagedRegistrationIsBoundToOneTurn(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	f.addTask("next", "agent-1", "task-1")
	run := f.start(t)
	var first LocalReceipt
	var firstLookup []byte
	for i, node := range []string{"task-1", "next"} {
		if i == 1 {
			run = f.report(t, run, "task-1", FeedbackFinish, "首项交付")
			run = f.end(t, run, "task-1", OutcomeSucceeded)
		}
		f.counts(t, 1, i+1, 0)
		sent := f.driver.sends[i]
		source := LocalSource{Client: sent.Client, Scope: f.driver.Scope(), Workspace: sent.Workspace,
			SessionID: sent.SessionID, MessageID: sent.MessageID, PreviousIdle: sent.PreviousIdle,
			Prompt: sent.Prompt, Model: sent.Model, ThinkingLevel: sent.ThinkingLevel}
		const title = "核对受管输入"
		id := rand.Text()
		request := func(key, name string, lookup bool) []byte {
			return streamJSON(t, localEnvelope{Version: LocalProtocol, Action: "connect", Lookup: lookup,
				Body: streamJSON(t, connectRequest{ID: key, Title: name})})
		}
		lookup := func(raw []byte) (LocalReceipt, error) {
			got, stored, err := f.LookupRegistration(ctx, sent.Client, sent.SessionID, sent.Workspace, raw)
			if err == nil && (stored.Prompt != "" || stored.Scope != source.Scope) {
				t.Fatal("回执查询暴露原文或丢失实例身份")
			}
			return got, err
		}
		if _, err := lookup(request(id, title, true)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("仅凭投递证据返回了未经登记的回执，%v", err)
		}
		wrong := source
		wrong.PreviousIdle = "msg_wrong"
		if _, err := f.HandleLocal(ctx, wrong, request(id, title, false)); !errors.Is(err, ErrConflict) {
			t.Fatalf("接受了错误的前一边界，%v", err)
		}
		registered, err := f.HandleLocal(ctx, source, request(id, title, false))
		if err != nil || registered.Turn != run.Execution.step(node).Turn || registered.RunID != run.ID || registered.RequestID != id {
			t.Fatalf("受管回连未绑定当前轮次，%+v，%v", registered, err)
		}
		if again, err := f.HandleLocal(ctx, source, request(id, title, false)); err != nil || again != registered {
			t.Fatalf("重复回连改变了回执，%+v，%v", again, err)
		}
		if _, err := f.HandleLocal(ctx, source, request(rand.Text(), title, false)); !errors.Is(err, ErrConflict) {
			t.Fatalf("同一轮次出现第二个登记编号，%v", err)
		}
		if _, err := lookup(request(id, "内容已改变", true)); !errors.Is(err, ErrConflict) {
			t.Fatalf("改动登记内容仍查到原回执，%v", err)
		}
		if i == 0 {
			first, firstLookup = registered, request(id, title, true)
		}
		if got, err := lookup(firstLookup); err != nil || got != first {
			t.Fatalf("首轮登记与其他轮次混淆，%+v，%v", got, err)
		}
		if after := f.read(t, run.ID); after.Revision != run.Revision || after.EventCount != run.EventCount {
			t.Fatal("已投递轮次的回连或查询改变了运行视图")
		}
	}
	f.counts(t, 1, 2, 0)
}

func TestWorkspaceEquivalenceAcrossConnectReconnectLookup(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	run := f.start(t)
	sent := f.driver.sends[0]
	variant := sent.Workspace + string(filepath.Separator)
	if runtime.GOOS == "windows" {
		variant = filepath.ToSlash(sent.Workspace)
		if len(variant) > 0 {
			if variant[0] >= 'A' && variant[0] <= 'Z' {
				variant = strings.ToLower(variant[:1]) + variant[1:]
			} else {
				variant = strings.ToUpper(variant[:1]) + variant[1:]
			}
		}
	}
	if !SameWorkspace(sent.Workspace, variant) || WorkspaceKey(sent.Workspace) != WorkspaceKey(variant) {
		t.Fatalf("等价工作区未归一：%q vs %q", sent.Workspace, variant)
	}
	if SameWorkspace(sent.Workspace, "relative/dir") || SameWorkspace(sent.Workspace, t.TempDir()) {
		t.Fatal("相对路径或不同目录误判为同一工作区")
	}
	id := rand.Text()
	body := streamJSON(t, connectRequest{ID: id, Title: "路径归一回连"})
	connectReq := streamJSON(t, localEnvelope{Version: LocalProtocol, Action: "connect", Body: body})
	lookupReq := streamJSON(t, localEnvelope{Version: LocalProtocol, Action: "connect", Lookup: true, Body: body})
	source := LocalSource{
		Client: sent.Client, Scope: f.driver.Scope(), Workspace: variant,
		SessionID: sent.SessionID, MessageID: sent.MessageID, PreviousIdle: sent.PreviousIdle,
		Prompt: sent.Prompt, Model: sent.Model, ThinkingLevel: sent.ThinkingLevel,
	}
	registered, err := f.HandleLocal(ctx, source, connectReq)
	if err != nil || registered.Turn != run.Execution.Steps[0].Turn {
		t.Fatalf("等价工作区路径未能回连受管轮次，%+v，%v", registered, err)
	}
	got, _, err := f.LookupRegistration(ctx, sent.Client, sent.SessionID, sent.Workspace, lookupReq)
	if err != nil || got != registered {
		t.Fatalf("规范工作区路径未能查回原登记回执，%+v，%v", got, err)
	}
	if _, _, err := f.LookupRegistration(ctx, sent.Client, sent.SessionID, t.TempDir(), lookupReq); !errors.Is(err, ErrConflict) {
		t.Fatalf("不同工作区误查回登记回执，%v", err)
	}
}
