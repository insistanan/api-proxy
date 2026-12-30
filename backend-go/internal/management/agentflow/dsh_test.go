package agentflow

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// ACP stdio 夹具：只回放协议帧，不启动客户端或调用模型。
type acpInput struct{ bytes.Buffer }

func (*acpInput) Close() error { return nil }

func TestDSH_ACPModelAndPermission(t *testing.T) {
	const replies = `{"jsonrpc":"2.0","id":1,"result":{"configOptions":[{"id":"model","currentValue":"[\"provider\",\"model\"]"},{"id":"reasoning_effort","currentValue":""}]}}
{"jsonrpc":"2.0","id":2,"result":{"configOptions":[{"id":"model","currentValue":"[\"provider\",\"model\"]"},{"id":"reasoning_effort","currentValue":"high"}]}}
{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"test"}}
{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"APX-FINISH msg_apxf_one\n结果"}}}}
{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled"}}
`
	input := &acpInput{}
	workspace := t.TempDir()
	s := &acpSession{stdin: input, scanner: bufio.NewScanner(strings.NewReader(replies)), workspace: workspace, id: "test"}
	d := &DSHDriver{sessions: map[string]*acpSession{s.id: s}}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.configure(&acpResponse{}, "provider/model", "high"); err != nil {
		t.Fatal(err)
	}
	d.expireIdle(s)
	request := SendRequest{Client: "dsh", SessionID: s.id, Workspace: workspace, MessageID: "msg_apxf_one", Prompt: "只读检查", Model: "provider/model", ThinkingLevel: "high"}
	if receipt, err := d.Send(t.Context(), request); err != nil || !receipt.Queued {
		t.Fatalf("未确认发送：%+v %v", receipt, err)
	}
	if _, err := d.Send(t.Context(), request); err == nil {
		t.Fatal("不能重复发送同一任务")
	}
	for {
		result, err := d.Observe(t.Context(), ObserveRequest{SessionID: s.id, Workspace: workspace, MessageID: request.MessageID})
		if err != nil {
			t.Fatal(err)
		}
		if result.State == ObserveQueued {
			continue
		}
		if result.EndOutcome != OutcomeInterrupted || result.Delivery != "" {
			t.Fatalf("取消后不能交付：%+v", result)
		}
		break
	}
	decoder := json.NewDecoder(input)
	for _, expected := range []string{"model", "reasoning_effort", "session/prompt", "cancelled"} {
		var got struct {
			Method string `json:"method"`
			Params struct {
				Config string `json:"configId"`
			} `json:"params"`
			Result struct {
				Outcome struct {
					Outcome string `json:"outcome"`
				} `json:"outcome"`
			} `json:"result"`
		}
		if err := decoder.Decode(&got); err != nil {
			t.Fatal(err)
		}
		if FirstNonEmpty(got.Params.Config, got.Method, got.Result.Outcome.Outcome) != expected {
			t.Fatalf("预期 %s，实际 %+v", expected, got)
		}
	}
}
