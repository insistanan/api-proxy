package agentflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func relayPlan() *nativeProposal {
	return &nativeProposal{Version: PlanVersion, Sessions: []string{"B", "C"}, Tasks: []nativeTask{
		{ID: "design", Session: "origin", Input: "设计，不提交", Model: "provider/first", ThinkingLevel: "high"},
		{ID: "build", Session: "B", Input: "实施，不提交", Model: "provider/second", ThinkingLevel: "high", Needs: []string{"design"}},
		{ID: "check", Session: "C", Input: "检查，不提交", Model: "provider/check", ThinkingLevel: "low", Needs: []string{"build"}},
		{ID: "fix", Session: "B", Input: "修正，不提交", Model: "provider/second", ThinkingLevel: "medium", Needs: []string{"check"}},
		{ID: "review", Session: "origin", Input: "验收，不提交", Model: "provider/manual", ThinkingLevel: "high", Needs: []string{"fix"}},
	}}
}

func (f *flowFixture) native(t *testing.T, p *nativeProposal) nativeInput {
	t.Helper()
	prompt := "@agent-orchestration 分析当前任务"
	if p != nil {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		prompt = "@agent-orchestration " + string(raw)
	}
	return nativeInput{Client: f.driver.ID(), Scope: f.driver.Scope(), Capabilities: f.agents[0],
		SessionID: "ses_origin", MessageID: "msg_origin", PreviousIdle: "end-before", Workspace: f.input.Graph.Nodes[0].WorkspacePath,
		Prompt: prompt, Model: "provider/first", ThinkingLevel: "high"}
}

func TestNativePlan_FreeTextOnlyRegistersCurrentInput(t *testing.T) {
	f := newFlowFixture(t)
	for _, prompt := range []string{"举例：让 provider/second 编译", "不要让 provider/second 编译", "同意", "检查附件里的计划", "先分析，完成后让 provider/second 编译，但不提交"} {
		source := f.native(t, nil)
		source.Prompt, source.SelectedSkill = prompt, true
		if _, err := compileNativePlan(source, "分析", "turn", relayPlan()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("自由文本被当成派发授权：%q，%v", prompt, err)
		}
		e, err := compileNativePlan(source, "分析", "turn", nil)
		if err != nil || len(e.Steps) != 1 || e.Plan.Tasks[0].Input != prompt || !e.Steps[0].InFlight {
			t.Fatalf("没有原样登记当前输入：%+v，%v", e, err)
		}
		source.SelectedSkill = false
		if _, err := compileNativePlan(source, "分析", "turn", nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("未选择技能仍被接入：%q", prompt)
		}
	}
}

func TestNativePlan_RequiresExactProposalAndCapabilities(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, relayPlan())
	for name, change := range map[string]func(*nativeProposal){
		"截断限制": func(p *nativeProposal) { p.Tasks[1].Input = "实施" },
		"调换顺序": func(p *nativeProposal) { p.Tasks[1], p.Tasks[2] = p.Tasks[2], p.Tasks[1] },
		"额外步骤": func(p *nativeProposal) { p.Tasks = append(p.Tasks, p.Tasks[1]) },
		"更换会话": func(p *nativeProposal) { p.Tasks[1].Session = "origin" },
		"修改依赖": func(p *nativeProposal) { p.Tasks[2].Needs = []string{"design"} },
		"擅自换模": func(p *nativeProposal) { p.Tasks[1].Model = "provider/first" },
		"降低档位": func(p *nativeProposal) { p.Tasks[1].ThinkingLevel = "low" },
	} {
		p := relayPlan()
		change(p)
		if _, err := compileNativePlan(source, "接力", "turn", p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 未拒绝：%v", name, err)
		}
	}
	for name, change := range map[string]func(*nativeProposal){
		"未知版本":  func(p *nativeProposal) { p.Version++ },
		"虚假首项":  func(p *nativeProposal) { p.Tasks[0].Model = "provider/second" },
		"空任务":   func(p *nativeProposal) { p.Tasks[2].Input = " " },
		"重复任务":  func(p *nativeProposal) { p.Tasks[2].ID = "build" },
		"重复会话":  func(p *nativeProposal) { p.Sessions[0] = "C" },
		"外部会话":  func(p *nativeProposal) { p.Tasks[1].Session = "ses_external" },
		"多根":    func(p *nativeProposal) { p.Tasks[1].Needs = nil },
		"隐式重排":  func(p *nativeProposal) { p.Tasks[1], p.Tasks[2] = p.Tasks[2], p.Tasks[1] },
		"环":     func(p *nativeProposal) { p.Tasks[1].Needs = []string{"review"} },
		"未知依赖":  func(p *nativeProposal) { p.Tasks[2].Needs = []string{"missing"} },
		"未知模型":  func(p *nativeProposal) { p.Tasks[2].Model = "provider/missing" },
		"不可用档位": func(p *nativeProposal) { p.Tasks[2].ThinkingLevel = "xhigh" },
		"缺失路由":  func(p *nativeProposal) { p.Tasks[2].Session = "" },
	} {
		p := relayPlan()
		change(p)
		if _, err := compileNativePlan(f.native(t, p), "接力", "turn", p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 未拒绝：%v", name, err)
		}
	}
	e, err := compileNativePlan(source, "接力", "turn", relayPlan())
	if err != nil {
		t.Fatal(err)
	}
	e.Plan.Tasks[1].Input = "不同的任务"
	if !errors.Is(e.index(), ErrConflict) {
		t.Fatal("修改计划后仍能沿用旧确认")
	}
}

func TestDecodeRequest_RejectsUndeclaredAndAmbiguousInput(t *testing.T) {
	for _, raw := range []string{`{"approved":true}`, `{"version":1,"VERSION":2}`, `{"tasks":[{"workspace":"elsewhere"}]}`,
		`{"tasks":[{"sessionId":"ses_external"}]}`, `{} {}`, `null`, `[]`, `{"tasks":` + strings.Repeat("[", 33) + strings.Repeat("]", 33) + `}`} {
		if err := DecodeRequest([]byte(raw), &nativeProposal{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("接受了歧义或未声明字段：%s，%v", raw, err)
		}
	}
	for _, raw := range []string{`{"script":"flow.py"}`, `{"followups":[]}`, `{"protocol":3}`, `{"prompt":"自行指定输入"}`} {
		if err := DecodeRequest([]byte(raw), &connectRequest{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("接受了旧登记参数：%s", raw)
		}
	}
}
