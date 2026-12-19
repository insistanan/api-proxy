package agentflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSkillDriver_AcceptsOnlyVerifiedCopies(t *testing.T) {
	var paths []string
	for range 3 {
		path := filepath.Join(t.TempDir(), "flow.py")
		if err := os.WriteFile(path, []byte("# test"), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	driver := &skillDriver{scripts: paths[:2]}
	if !driver.Accepts(paths[0]) || !driver.Accepts(paths[1]) || driver.Accepts(paths[2]) {
		t.Fatal("未按已核验的脚本路径准入")
	}
	if err := CheckSkillDriver("other-client"); err == nil {
		t.Fatal("未支持的客户端不能进入 Skill 安装探测")
	}
}

// 使用临时运行库和真实 Skill 脚本，只替换 OpenCode 的 HTTP 传输，不启动客户端或调用模型。
func TestOpenCodeDriver_ControlAcrossRuntimeBoundary(t *testing.T) {
	python, err := skillPython(t.Context())
	if err != nil {
		t.Skipf("无法运行本机 Skill 回归：%v", err)
	}
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET phase='running',dirty=1,
		session_id='ses_a',message_id='msg_target' WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(), `INSERT INTO flow_turn_boundaries(turn_id,previous_idle) VALUES (?, 'msg_before')`, first.ID); err != nil {
		t.Fatal(err)
	}
	run = f.advanceRun(t, run, "pause", "task-1")
	pause := f.expectCall(t, "interrupt")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db := filepath.Join(filepath.Dir(f.assets), "runtime.db")
	args := append(python[1:], "-I", "-B", "-X", "utf8", filepath.Join("testdata", "opencode_test.py"), db, pause.ID, strconv.FormatInt(pause.Revision, 10))
	cmd := exec.CommandContext(ctx, python[0], args...)
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("本机 Skill 回归失败：%v\n%s", err, out)
	}
	run = f.advanceRun(t, run, "", "")
	if step := run.Execution.step("task-1"); step.Status != "paused" || step.MessageID != "msg_target" || !step.Sent {
		t.Fatalf("原生中断结果未回到原任务：%+v", step)
	}
	f.expectCall(t, "")
}
