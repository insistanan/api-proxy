package opencodev2

import (
	"encoding/json"
	"testing"
)

func mockInstruction(t *testing.T, id string) marker {
	t.Helper()
	var m marker
	if err := json.Unmarshal([]byte(`{"type":"synthetic","metadata":{"instruction":{"paths":["/workspace/instructions.md"]}}}`), &m); err != nil {
		t.Fatal(err)
	}
	m.ID = id
	return m
}

func TestBoundary_InstructionLoadingKeepsTargetEnd(t *testing.T) {
	instruction := mockInstruction(t, "msg_instruction")
	for _, tc := range []struct {
		name   string
		raw    string
		loaded bool
	}{
		{"自动加载指令", `{"type":"synthetic","metadata":{"instruction":{"paths":["/workspace/instructions.md"]}}}`, true},
		{"外部补充", `{"type":"synthetic"}`, false},
		{"仅显示描述相同", `{"type":"synthetic","description":"Loaded AGENTS.md","text":"Instructions from: AGENTS.md"}`, false},
		{"空指令来源", `{"type":"synthetic","metadata":{"instruction":{"paths":[]}}}`, false},
		{"用户输入带元数据", `{"type":"user","metadata":{"instruction":{"paths":["/workspace/instructions.md"]}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var injected marker
			if err := json.Unmarshal([]byte(tc.raw), &injected); err != nil {
				t.Fatal(err)
			}
			injected.ID = "msg_injected"
			var b boundary
			items := []marker{
				{ID: "msg_end", Type: "idle", Outcome: "succeeded"}, injected,
				{ID: "msg_target", Type: "user"}, instruction,
				{ID: "msg_before", Type: "idle", Outcome: "succeeded"},
			}
			for _, m := range items {
				stop, err := b.accept(m, "msg_target")
				if err != nil {
					t.Fatal(err)
				}
				if stop {
					break
				}
			}
			if b.user.ID != "msg_target" || b.previous.ID != "msg_before" {
				t.Fatalf("目标输入或前一边界丢失：%+v", b)
			}
			if tc.loaded {
				if b.changed || b.extra || b.end.ID != "msg_end" || b.end.Outcome != "succeeded" {
					t.Fatalf("自动加载指令破坏了原轮次结束证据：%+v", b)
				}
			} else if !b.changed || !b.extra || b.end.ID != "msg_end" {
				t.Fatalf("人工补充应保留中断核对标记，但不能清除结束证据：%+v", b)
			}
		})
	}
}
