package agentflow

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func numberedTasks(n int) []TaskSpec {
	tasks := make([]TaskSpec, n)
	for i := range tasks {
		tasks[i].ID = "task-" + strconv.Itoa(i)
	}
	return tasks
}

func TestOrderTasks_NewlyReadyPrecedesLaterRoots(t *testing.T) {
	// 每次解锁都跨越位图字边界，末尾还有一个始终就绪的独立任务。
	tasks := numberedTasks(MaxFlowNodes)
	for i := 0; i < 192; i++ {
		tasks[i].Needs = []string{tasks[i+1].ID}
	}
	ordered, err := orderTasks(tasks)
	if err != nil {
		t.Fatal(err)
	}
	if len(ordered) != len(tasks) {
		t.Fatalf("返回了 %d 个任务，期望 %d 个", len(ordered), len(tasks))
	}
	for i, task := range ordered {
		want := i
		if i <= 192 {
			want = 192 - i
		}
		if task.ID != tasks[want].ID {
			t.Fatalf("第 %d 项为 %s，期望 %s", i, task.ID, tasks[want].ID)
		}
	}
}

func TestOrderTasks_RejectsInvalidDependencies(t *testing.T) {
	for name, tasks := range map[string][]TaskSpec{
		"重复标识": {{ID: "a"}, {ID: "a"}},
		"缺失":   {{ID: "a", Needs: []string{"b"}}},
		"自环":   {{ID: "a", Needs: []string{"a"}}},
		"重复边":  {{ID: "a"}, {ID: "b", Needs: []string{"a", "a"}}},
		"局部环":  {{ID: "a"}, {ID: "b", Needs: []string{"c"}}, {ID: "c", Needs: []string{"b"}}},
	} {
		if _, err := orderTasks(tasks); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 未拒绝：%v", name, err)
		}
	}
}

func BenchmarkOrderTasks(b *testing.B) {
	for _, n := range []int{3, MaxFlowNodes} {
		for _, shape := range []string{"ordered", "reverse", "independent"} {
			b.Run(shape+"/"+strconv.Itoa(n), func(b *testing.B) {
				tasks := numberedTasks(n)
				for i := 1; i < n; i++ {
					switch shape {
					case "ordered":
						tasks[i].Needs = []string{tasks[i-1].ID}
					case "reverse":
						tasks[i-1].Needs = []string{tasks[i].ID}
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := orderTasks(tasks); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestRelayTarget_RequiresStandaloneIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		worker nativeTask
	}{
		{`读取 C:\tools\Pi 目录`, nativeTask{Client: "pi"}},
		{"使用 provider/model#high 实施", nativeTask{Model: "provider/model", ThinkingLevel: "high"}},
		{"让 OpenCode 按 #high 标签查找", nativeTask{ThinkingLevel: "high"}},
	} {
		if err := verifyRelayTarget(tc.prompt, tc.worker); !errors.Is(err, ErrInvalid) {
			t.Errorf("误认接力目标：%s，%v", tc.prompt, err)
		}
	}
}

func BenchmarkRelayTarget(b *testing.B) {
	prompt := strings.Repeat("分析 API 和 provider/pi 的日志。", 1000) + "交给 Claude Code 用 provider/model 实施，等级 high"
	worker := nativeTask{Client: "claude", Model: "provider/model", ThinkingLevel: "high"}
	b.SetBytes(int64(len(prompt)))
	b.ReportAllocs()
	for b.Loop() {
		if err := verifyRelayTarget(prompt, worker); err != nil {
			b.Fatal(err)
		}
	}
}
