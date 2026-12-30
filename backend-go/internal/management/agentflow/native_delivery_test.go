package agentflow

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeTask_DirectDeliveryAndReview(t *testing.T) {
	for _, tc := range []struct{ client, name string }{{"dsh", "DSH"}, {"pi-roam", "Pi Roam"}} {
		t.Run(tc.client, func(t *testing.T) {
			f, src, req := shortRelay(t)
			src.Prompt = "交给 " + tc.name + " 做只读检查，回来验收"
			src.ClientCapabilities = map[string]InstalledAgent{tc.client: {ID: tc.client, Installed: true, Managed: true}}
			req.Handoff = &handoff{Client: tc.client, Brief: "只读检查", RegistrationOnly: true, ReturnToOrigin: true}
			driver := &recordingDriver{client: tc.client, scope: "direct"}
			f.resolve = func(_ context.Context, c string) (AgentDriver, error) {
				if c == tc.client {
					return driver, nil
				}
				return f.driver, nil
			}
			r, err := f.HandleLocal(t.Context(), src, localWire(t, "connect", req, false))
			if err != nil {
				t.Fatal(err)
			}
			run := f.end(t, f.advance(t, r.RunID), "start", OutcomeSucceeded)
			if len(driver.sends) != 1 || strings.Contains(driver.sends[0].Prompt, "登记当前轮次") || strings.Contains(driver.sends[0].Prompt, "调用 history") {
				t.Fatalf("原生派发异常：%+v", run.Execution.Steps)
			}
			msg := driver.sends[0].MessageID
			driver.onObserve = func(ObserveRequest) (ObserveResult, error) {
				return nativeResult(msg, "idle-"+msg, "APX-FINISH "+msg+"\n检查结果"), nil
			}
			run = f.end(t, run, "work", OutcomeSucceeded)
			if run.Execution.step("work").Delivery != "检查结果" || len(f.driver.sends) != 1 || f.driver.sends[0].SessionID != src.SessionID || !strings.Contains(f.driver.sends[0].Prompt, "检查结果") {
				t.Fatalf("验收未回原会话：%+v", run.Execution.Steps)
			}
		})
	}
}

func TestNativeTask_RejectAmbiguousOrWrongTarget(t *testing.T) {
	for _, name := range []string{"Pi Roam", "pi-roam", "PIROAM", "Pi  Roam", "dsh"} {
		for _, client := range []string{"pi", "opencode"} {
			if verifyRelayTarget("交给 "+name+" 用 a/b 处理", nativeTask{Client: client, Model: "a/b"}) == nil {
				t.Fatalf("%s 错派到 %s", name, client)
			}
		}
	}
	for _, text := range []string{"普通回复", "APX-FINISH other\n旧结果", "APX-FINISH current\n  ", "APX-FINISH current\n" + strings.Repeat("a", MaxContentBytes+1)} {
		got := nativeResult("current", "idle", text)
		if got.Delivery != "" || got.EndOutcome == OutcomeSucceeded {
			t.Fatal("误认原生交付")
		}
	}
}

func TestDSH_OnlyCommittedLastAssistantText(t *testing.T) {
	var stream strings.Builder
	stream.WriteString(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","content":[]}}}` + "\n")
	for _, v := range []struct{ session, kind, id, text string }{{"s", "agent_message_chunk", "first", "早期答复"}, {"s", "agent_thought_chunk", "last", "推理"}, {"other", "agent_message_chunk", "last", "错误来源"}, {"s", "agent_message_chunk", "last", "APX-FINISH msg\n"}, {"s", "agent_message_chunk", "last", "结果"}} {
		if err := json.NewEncoder(&stream).Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": v.session, "update": map[string]any{"sessionUpdate": v.kind, "messageId": v.id, "content": map[string]string{"type": "text", "text": v.text}}}}); err != nil {
			t.Fatal(err)
		}
	}
	stream.WriteString(`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}`)
	for _, seq := range []int{4, 5} {
		s := acpSession{seq: seq, scanner: bufio.NewScanner(strings.NewReader(stream.String())), id: "s", message: "msg"}
		s.settle(&DSHDriver{})
		s.expire.Stop()
		if seq == 4 && s.result.Delivery != "结果" || seq == 5 && s.result.State != ObserveUnknown {
			t.Fatalf("ACP 轮次匹配异常：%+v", s.result)
		}
	}
}

func TestNativeHandoff_CodexExplicitOnly(t *testing.T) {
	f, src, req := shortRelay(t)
	f.driver.client = "codex"
	src.Client = "codex"
	src.Capabilities.ID = "codex"
	src.Prompt = "$agent-orchestration 交给 Codex 只读检查，回来验收"
	req.ID = rand.Text()
	req.Handoff = &handoff{Client: "codex", Brief: "只读检查", RegistrationOnly: true, ReturnToOrigin: true}
	if _, err := f.HandleLocal(t.Context(), src, localWire(t, "connect", req, false)); err == nil {
		t.Fatal("复用 OpenCode 自动授权")
	}
	src.SelectedSkill = true
	if _, err := f.HandleLocal(t.Context(), src, localWire(t, "connect", req, false)); err != nil {
		t.Fatal(err)
	}
}
