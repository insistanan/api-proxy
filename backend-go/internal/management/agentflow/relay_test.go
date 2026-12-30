package agentflow

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNaturalRelay_BindsCurrentInputAndLimitsScope(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	source.Client = "opencode"
	source.Prompt = "先分析。\n再交给 Codex 修复，不要编译，回来验收。"
	source.ClientCapabilities = map[string]InstalledAgent{"codex": {ID: "codex", Installed: true, Managed: true}}
	plan := &nativeProposal{Version: PlanVersion, Sessions: []string{"work"}, Tasks: []nativeTask{
		{ID: "analysis", Session: "origin", Input: "分析"},
		{ID: "work", Session: "work", Client: "codex", Input: "按方案修复目录索引", Needs: []string{"analysis"}},
		{ID: "review", Session: "origin", Input: "验收", Needs: []string{"work"}},
	}}
	if err := verifyProposal(source, plan); !errors.Is(err, ErrInvalid) {
		t.Fatalf("默认不应授权免点选：%v", err)
	}
	source.Policy.NaturalRelay = true
	exec, err := compileNativePlan(t.Context(), source, "接力", "turn", plan)
	if err != nil {
		t.Fatal(err)
	}
	if exec.Steps[0].Delivery != "" || exec.Plan.Tasks[1].RetryLimit != 0 || exec.Plan.Tasks[1].Input != plan.Tasks[1].Input {
		t.Fatal("免点选跳过分析、更改配置或覆盖任务")
	}
	exec.Steps[0].Status, exec.Steps[0].Delivery = RunStatusCompleted, "方案"
	u := &update{}
	u.Execution = exec
	prompt, _, err := u.originalPrompt(&exec.Plan.Tasks[1])
	if err != nil || !strings.Contains(prompt, source.Prompt) || !strings.Contains(prompt, plan.Tasks[1].Input) {
		t.Fatalf("用户约束和任务正文必须并存：%s %v", prompt, err)
	}
	source.Prompt = `{"error":"bad request"}` + "\n交给 Codex 修复 API"
	if err := verifyProposal(source, plan); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*nativeProposal){
		"目标不符": func(p *nativeProposal) { p.Tasks[1].Client = "pi" },
		"另开会话": func(p *nativeProposal) { p.Sessions = append(p.Sessions, "other") },
		"指定模型": func(p *nativeProposal) { p.Tasks[1].Model = "provider/other" },
		"跳过依赖": func(p *nativeProposal) { p.Tasks[2].Needs = []string{"analysis"} },
	} {
		p := *plan
		p.Tasks = slices.Clone(plan.Tasks)
		change(&p)
		if err := verifyProposal(source, &p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s 未拒绝：%v", name, err)
		}
	}
}

func TestNaturalRelay_UsesRequestedWorkerConfigOnly(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	source.Client = "opencode"
	source.Prompt = "按上述方案执行，实施模型 local-m/deepseek，思考等级 high，完成后回本会话验收。"
	source.Capabilities.Models = []AgentModelOption{{ID: "local-m/deepseek", ThinkingLevels: []string{"high"}}}
	plan := &nativeProposal{RegistrationOnly: true, Version: PlanVersion, Sessions: []string{"work"}, Tasks: []nativeTask{
		{ID: "start", Session: "origin", Input: "登记方案"},
		{ID: "build", Session: "work", Client: "opencode", Input: "实施", Model: "local-m/deepseek", ThinkingLevel: "high", Needs: []string{"start"}},
		{ID: "review", Session: "origin", Input: "验收", Needs: []string{"build"}},
	}}
	if err := verifyProposal(source, plan); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "自动接力未开启") {
		t.Fatalf("未启用时应说明如何授权：%v", err)
	}
	source.Policy.NaturalRelay = true
	exec, err := compileNativePlan(t.Context(), source, "实施", "turn", plan)
	if err != nil {
		t.Fatal(err)
	}
	worker := exec.sessionSpec("work")
	review := exec.Plan.Tasks[2]
	if !exec.Plan.Authorization.automaticRelay() || exec.Steps[0].Delivery == "" || worker.Client != "opencode" ||
		worker.Model != "local-m/deepseek" || worker.ThinkingLevel != "high" || review.Model != "" || review.ThinkingLevel != "" {
		t.Fatalf("自动接力未保留授权范围或任务配置：%+v", exec.Plan)
	}
	for _, prompt := range []string{
		"用 local-m/deepseek-v2 实施，思考等级 high",
		"用 other/local-m/deepseek 实施，思考等级 high",
		"用 local-m/deepseek 实施，思考等级 xhigh",
		"让 Pi 用 local-m/deepseek 实施，思考等级 high",
	} {
		source.Prompt = prompt
		if err := verifyProposal(source, plan); !errors.Is(err, ErrInvalid) {
			t.Errorf("未拒绝与输入不符的配置：%s，%v", prompt, err)
		}
	}
	source.Prompt = "交给 OpenCode 用 local-m/deepseek 实施，思考等级 low"
	plan.Tasks[1].ThinkingLevel = "low"
	if _, err := compileNativePlan(t.Context(), source, "实施", "turn", plan); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "不支持思考等级") {
		t.Fatalf("未按目标模型核对思考等级：%v", err)
	}
}

func TestNaturalRelay_NamedClientAndConfig(t *testing.T) {
	worker := nativeTask{Client: "pi", Model: "local-m/pi", ThinkingLevel: "high"}
	if err := verifyRelayTarget("交给 Pi 用 `local-m/pi` 修复，等级 high", worker); err != nil {
		t.Fatal(err)
	}
	if err := verifyRelayTarget("用 local-m/pi 修复 API，等级 high", worker); !errors.Is(err, ErrInvalid) {
		t.Fatalf("从模型名或 API 中误认 Pi：%v", err)
	}
}

func TestConnect_ClosedRunDoesNotAuthorizeNewPlan(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	receipt, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "第一次"})
	if err != nil {
		t.Fatal(err)
	}
	run := f.report(t, f.advance(t, receipt.RunID), "task-1", FeedbackFinish, "交付")
	f.end(t, run, "task-1", OutcomeSucceeded)
	source.MessageID, source.Prompt = "msg_next", "讨论其他问题"
	if _, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "第二次", Plan: relayPlan()}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("复用了旧运行的授权：%v", err)
	}
}

func TestImageHandoff_RequiresBothPolicyAndDirectDependency(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f := newFlowFixture(t)
		p := relayPlan()
		p.Tasks[1].UseOriginImages = true
		source := f.native(t, p)
		source.Policy.ShareImages = enabled
		source.Images = [][]byte{testImage(t)}
		r, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "看图", Plan: p})
		if err != nil {
			t.Fatal(err)
		}
		run := f.report(t, f.advance(t, r.RunID), "design", FeedbackFinish, "截图现象与验收条件")
		f.end(t, run, "design", OutcomeSucceeded)
		f.counts(t, 1, 1, 0)
		sent := f.driver.sends[0]
		if (len(sent.Images) == 1) != enabled || !strings.Contains(sent.Prompt, "截图现象与验收条件") {
			t.Fatalf("图文交接与授权不符：%+v", sent)
		}
		p.Tasks[2].UseOriginImages = true
		if _, err := compileNativePlan(t.Context(), f.native(t, p), "间接看图", "turn", p); !errors.Is(err, ErrInvalid) {
			t.Fatal("允许间接依赖访问原图")
		}
	}
}
