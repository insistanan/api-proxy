package codexrpc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestExternalOrigin_RequireOutstandingSkillCall(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	thread := nativeThread{ID: "external", Path: filepath.Join(dir, "rollout-external.jsonl"), Turns: []nativeTurn{{ID: "current", Status: "interrupted"}}}
	if result := thread.observeOrigin(originPrefix + "current"); result.State != agentflow.ObserveUnknown {
		t.Fatal("未加载的外部会话没有真实结束时间")
	}
	paths := []string{filepath.Join(home, "skill", "SKILL.md")}
	command := fmt.Sprintf(`python -X utf8 "%s" connect --input-file "%s" --remove-input`, filepath.Join(home, "skill", "scripts", "flow.py"), filepath.Join(home, "input.json"))
	const started = `{"type":"event_msg","payload":{"type":"task_started","turn_id":"current"}}` + "\n"
	for _, tc := range []struct {
		name, cmd, suffix string
		age               time.Duration
		allowed           bool
	}{
		{"active", command, "", 0, true},
		{"unrelated", command + " extra", "", 0, false},
		{"old", command, "", 3 * time.Minute, false},
		{"returned", command, `{"type":"response_item","payload":{"type":"function_call_output","call_id":"one"}}`, 0, false},
		{"aborted", command, `{"type":"event_msg","payload":{"type":"turn_aborted"}}`, 0, false},
		{"changed", command, started, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := json.Marshal(map[string]string{"cmd": tc.cmd})
			if err != nil {
				t.Fatal(err)
			}
			line, err := json.Marshal(map[string]any{"timestamp": time.Now().Add(-tc.age), "type": "response_item", "payload": map[string]string{"type": "function_call", "name": "exec_command", "call_id": "one", "arguments": string(args)}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(thread.Path, []byte(started+string(line)+"\n"+tc.suffix), 0600); err != nil {
				t.Fatal(err)
			}
			if thread.pendingSkillCall(home, paths) != tc.allowed {
				t.Fatal("外部调用边界判断错误")
			}
		})
	}
}
