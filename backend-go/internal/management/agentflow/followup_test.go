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

func TestNativePlan_FreeTextSupportsProposalAndRequiresSkillOrPrefix(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	source.Prompt, source.SelectedSkill = "先分析，完成后让 provider/second 实施，再由 provider/check 检查，最后回到本会话验收，不提交", true
	e, err := compileNativePlan(t.Context(), source, "分析", "turn", relayPlan())
	if err != nil || len(e.Steps) != 5 || len(e.Sessions) != 3 || !e.Steps[0].InFlight {
		t.Fatalf("自然语言未能生成完整接力计划：%+v，%v", e, err)
	}
	single, err := compileNativePlan(t.Context(), source, "分析", "turn", nil)
	if err != nil || len(single.Steps) != 1 || single.Plan.Tasks[0].Input != source.Prompt || !single.Steps[0].InFlight {
		t.Fatalf("没有原样登记当前输入：%+v，%v", single, err)
	}
	source.SelectedSkill = false
	if _, err := compileNativePlan(t.Context(), source, "分析", "turn", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未选择技能仍被接入：%q", source.Prompt)
	}
	if _, err := compileNativePlan(t.Context(), source, "分析", "turn", relayPlan()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未选择技能的自由文本仍生成计划：%q", source.Prompt)
	}
}

func TestNativePlan_DefaultsOriginConfigAndNewSessionThinkingLevel(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	source.Prompt, source.SelectedSkill = "@agent-orchestration 新开会话分析并回到本会话汇总", true
	p := &nativeProposal{Version: PlanVersion, Sessions: []string{"review"}, Tasks: []nativeTask{
		{ID: "scope", Session: "origin", Input: "确定范围"},
		{ID: "audit", Session: "review", Input: "分析代码", Model: "provider/second", Needs: []string{"scope"}},
		{ID: "score", Session: "origin", Input: "汇总评分", Needs: []string{"audit"}},
	}}
	e, err := compileNativePlan(t.Context(), source, "代码评估", "turn", p)
	if err != nil {
		t.Fatalf("省略默认配置时应自动继承：%v", err)
	}
	if e.Plan.Tasks[0].Model != source.Model || e.Plan.Tasks[0].ThinkingLevel != source.ThinkingLevel ||
		e.sessionSpec("review").ThinkingLevel != "default" ||
		e.Plan.Tasks[2].Model != "" || e.Plan.Tasks[2].ThinkingLevel != "" {
		t.Fatalf("未按预期继承模型或思考等级：%+v", e.Plan.Tasks)
	}
}

func TestNativePlan_CrossClientPiDispatch(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	source.Prompt, source.SelectedSkill = "@agent-orchestration 新开一个 pi 对话用 local-m/deepseek 修复并回原会话验收", true
	source.ClientCapabilities = map[string]InstalledAgent{
		source.Client: source.Capabilities,
		"pi": {
			ID:        "pi",
			Installed: true,
			Managed:   true,
			Models:    []AgentModelOption{{ID: "local-m/deepseek", ThinkingLevels: []string{"high", "default"}}},
		},
	}
	p := &nativeProposal{Version: PlanVersion, Sessions: []string{"pi-fix"}, Tasks: []nativeTask{
		{ID: "plan", Session: "origin", Input: "明确修复方案"},
		{ID: "fix", Session: "pi-fix", Client: "pi", Input: "执行修复", Model: "local-m/deepseek", ThinkingLevel: "high", Needs: []string{"plan"}},
		{ID: "accept", Session: "origin", Input: "验收修改", Needs: []string{"fix"}},
	}}
	e, err := compileNativePlan(t.Context(), source, "跨端修复", "turn", p)
	if err != nil {
		t.Fatalf("跨客户端派发 Pi 失败：%v", err)
	}
	if e.session("pi-fix").Client != "pi" || e.session("origin").Client != source.Client {
		t.Fatalf("会话客户端分配错误：origin=%s pi-fix=%s", e.session("origin").Client, e.session("pi-fix").Client)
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
		if _, err := compileNativePlan(t.Context(), source, "接力", "turn", p); !errors.Is(err, ErrInvalid) {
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
		if _, err := compileNativePlan(t.Context(), f.native(t, p), "接力", "turn", p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 未拒绝：%v", name, err)
		}
	}
	e, err := compileNativePlan(t.Context(), source, "接力", "turn", relayPlan())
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
