package pirpc

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 模拟 Pi 的逐行 RPC 响应；经过真实请求编码、回执匹配、配置与发送逻辑。
type rpcFixture struct {
	session  *rpcSession
	commands []string
	model    string
	level    string
	clamp    bool
	response func(*rpcResponse)
}

func (f *rpcFixture) Close() error { return nil }

func (f *rpcFixture) Write(raw []byte) (int, error) {
	var request struct{ ID, Type, Level, ModelID string }
	if err := json.Unmarshal(raw, &request); err != nil {
		return 0, err
	}
	f.commands = append(f.commands, request.Type)
	var data any
	switch request.Type {
	case "get_state":
		data = map[string]any{"sessionId": f.session.id, "model": map[string]string{"provider": "example", "id": f.model}, "thinkingLevel": f.level}
	case "set_model":
		f.model, f.level = request.ModelID, "low"
	case "prompt":
		data = map[string]string{"disposition": "started"}
	case "get_available_thinking_levels":
		data = map[string]any{"levels": []string{"off", "low", "high", "max"}}
	case "set_thinking_level":
		if !f.clamp {
			f.level = request.Level
		}
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	resp := rpcResponse{ID: request.ID, Type: "response", Command: request.Type, Success: true, Data: encoded}
	if f.response != nil {
		f.response(&resp)
	}
	f.session.deliverResponse(resp)
	return len(raw), nil
}

func TestPiConfigure_FailedReadbackKeepsKnownSession(t *testing.T) {
	for _, config := range []struct{ model, level string }{{model: "example/next", level: "default"}, {level: "high"}} {
		s := &rpcSession{id: "pi_sample", pending: make(map[string]chan rpcResponse)}
		fixture := &rpcFixture{session: s, model: "current", level: "low"}
		var reads int
		fixture.response = func(resp *rpcResponse) {
			if resp.Command == "get_state" {
				reads++
				if reads == 2 {
					resp.Success, resp.Error = false, "读取失败"
				}
			}
		}
		s.stdin = fixture
		identity, err := s.configure(t.Context(), config.model, config.level, false)
		if err == nil || identity.SessionID != s.id || identity.Model != "example/current" || identity.ThinkingLevel != "low" {
			t.Fatalf("配置写入后丢失了已确认的身份：%+v，%v", identity, err)
		}
	}
}

func TestPiSend_DistinguishesRejectedAndUnconfirmedPrompt(t *testing.T) {
	for _, mode := range []string{"拒绝", "扩展接管", "回执错位"} {
		t.Run(mode, func(t *testing.T) {
			s := &rpcSession{id: "pi_sample", workspace: t.TempDir(), pending: make(map[string]chan rpcResponse), turns: make(map[string]*turnRecord)}
			fixture := &rpcFixture{session: s, model: "current", level: "low"}
			fixture.response = func(resp *rpcResponse) {
				if resp.Command != "prompt" {
					return
				}
				switch mode {
				case "拒绝":
					resp.Success, resp.Error = false, "拒绝"
				case "扩展接管":
					resp.Data = json.RawMessage(`{"disposition":"handled"}`)
				case "回执错位":
					resp.Command = "other"
				}
			}
			s.stdin = fixture
			d := &Driver{sessions: map[string]*rpcSession{s.id: s}}
			_, err := d.Send(t.Context(), agentflow.SendRequest{SessionID: s.id, Workspace: s.workspace, MessageID: "msg_test", ThinkingLevel: "default", Prompt: "分析"})
			var failure *agentflow.DriverError
			if !errors.As(err, &failure) {
				t.Fatalf("未返回驱动错误：%v", err)
			}
			if mode == "拒绝" {
				if failure.Kind != agentflow.DriverRejected || len(s.turns) != 0 {
					t.Fatal("明确拒绝未释放未投递轮次")
				}
				return
			}
			result, err := d.Observe(t.Context(), agentflow.ObserveRequest{SessionID: s.id, MessageID: "msg_test"})
			if err != nil || failure.Kind != agentflow.DriverUnknown || result.State != agentflow.ObserveUnknown || len(s.turns) != 1 {
				t.Fatalf("未知结果丢失了原消息或被当作入队：%+v，%v", result, err)
			}
		})
	}
}

func TestPiSend_RequiresEffectiveConfigurationBeforePrompt(t *testing.T) {
	for _, tc := range []struct {
		name, model, level, wantModel, wantLevel string
		keep, clamp, reject                      bool
	}{
		{name: "原生默认", level: "default", wantModel: "example/current", wantLevel: "low"},
		{name: "指定 high", level: "high", wantModel: "example/current", wantLevel: "high"},
		{name: "换模后显式 max", model: "example/next", level: "max", wantModel: "example/next", wantLevel: "max"},
		{name: "沿用不改配置", model: "example/old", level: "high", keep: true, wantModel: "example/current", wantLevel: "low"},
		{name: "不支持的等级", level: "xhigh", reject: true},
		{name: "设置成功但实际降档", level: "high", clamp: true, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &rpcSession{id: "pi_sample", workspace: t.TempDir(), pending: make(map[string]chan rpcResponse), turns: make(map[string]*turnRecord)}
			fixture := &rpcFixture{session: s, model: "current", level: "low", clamp: tc.clamp}
			s.stdin = fixture
			d := &Driver{sessions: map[string]*rpcSession{s.id: s}}
			receipt, err := d.Send(t.Context(), agentflow.SendRequest{SessionID: s.id, Workspace: s.workspace, Client: d.ID(),
				MessageID: "msg_test", Model: tc.model, ThinkingLevel: tc.level, KeepModel: tc.keep, Prompt: "只读分析"})
			if tc.reject {
				if err == nil || slices.Contains(fixture.commands, "prompt") || len(s.turns) != 0 {
					t.Fatalf("未核实配置就发送了输入：%v，%v", fixture.commands, err)
				}
				return
			}
			if err != nil || !receipt.Queued || receipt.Model != tc.wantModel || receipt.ThinkingLevel != tc.wantLevel {
				t.Fatalf("未返回实际配置：%+v，%v", receipt, err)
			}
			if tc.keep && !slices.Equal(fixture.commands, []string{"get_state", "prompt"}) {
				t.Fatalf("沿用配置时意外写入：%v", fixture.commands)
			}
		})
	}
}
