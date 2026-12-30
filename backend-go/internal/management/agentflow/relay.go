package agentflow

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// RelayPolicy 由网关读取，不能由模型提案开启。
type RelayPolicy struct {
	NaturalRelay bool
	AutoResume   bool
	ShareImages  bool
	ShareHistory bool
}

func explicitRelay(prompt string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(prompt), "@agent-orchestration")
	return ok && (rest == "" || strings.ContainsAny(rest[:1], " \r\n\t"))
}

// 智能体判断派发意图；自动加载技能不等于用户显式选择，仍须核对本条输入和接力范围。
func verifyNaturalRelay(source nativeInput, p *nativeProposal) error {
	if source.Client != "opencode" {
		return fmt.Errorf("%w: 仅支持从 OpenCode 发起自动接力", ErrInvalid)
	}
	if !source.Policy.NaturalRelay {
		return fmt.Errorf("%w: 自动接力未开启，请在「智能体编排 → 原生会话接力设置」开启「授权 OpenCode 自动接力」，或为本次任务选择编排技能", ErrInvalid)
	}
	if p == nil || len(p.Sessions) != 1 || len(p.Tasks) < 2 || len(p.Tasks) > 3 {
		return fmt.Errorf("%w: 自动接力仅支持一个新会话和可选的原会话验收，其他计划请显式选择编排技能", ErrInvalid)
	}
	worker := p.Tasks[1]
	if worker.Session != p.Sessions[0] || p.Tasks[0].Session != "origin" {
		return fmt.Errorf("%w: 自动接力须从原会话交给新会话", ErrInvalid)
	}
	if len(p.Tasks) == 3 {
		review := p.Tasks[2]
		if review.Session != "origin" || review.Model != "" || review.ThinkingLevel != "" {
			return fmt.Errorf("%w: 自动接力的验收须回原会话并沿用其配置", ErrInvalid)
		}
	}
	for i, task := range p.Tasks[1:] {
		if !slices.Equal(task.Needs, []string{p.Tasks[i].ID}) {
			return fmt.Errorf("%w: 自动接力的每一步只能依赖上一步", ErrInvalid)
		}
	}
	return verifyRelayTarget(source.Prompt, worker)
}

var spacedRoam = regexp.MustCompile(`(?i)\bpi[ \t]+roam\b`)

func verifyRelayTarget(prompt string, worker nativeTask) error {
	if spacedRoam.MatchString(prompt) {
		prompt = spacedRoam.ReplaceAllString(prompt, "pi-roam")
	}
	// 模型、变体和路径作为完整标识核对，不能从 provider/pi 或 model#high 中截取授权。
	fields := strings.FieldsFuncSeq(prompt, func(r rune) bool {
		alphanumeric := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		return !alphanumeric && !strings.ContainsRune("_./-+:@[]#\\", r)
	})
	client := FirstNonEmpty(worker.Client, "opencode")
	var named, matched bool
	modelOK, levelOK := worker.Model == "", worker.ThinkingLevel == ""
	for field := range fields {
		id := strings.TrimPrefix(strings.TrimSuffix(field, "."), ":")
		if strings.HasPrefix(id, "[") && strings.HasSuffix(id, "]") {
			id = id[1 : len(id)-1]
		}
		modelOK = modelOK || id == worker.Model
		levelOK = levelOK || id == worker.ThinkingLevel
		name := strings.Trim(id, "@:")
		switch {
		case strings.EqualFold(name, "opencode"):
			name = "opencode"
		case strings.EqualFold(name, "codex"):
			name = "codex"
		case strings.EqualFold(name, "claude"), strings.EqualFold(name, "claudecode"):
			name = "claude"
		case strings.EqualFold(name, "dsh"):
			name = "dsh"
		case strings.EqualFold(name, "pi-roam"), strings.EqualFold(name, "piroam"):
			name = "pi-roam"
		case strings.EqualFold(name, "pi"):
			name = "pi"
		default:
			continue
		}
		named = true
		matched = matched || name == client
		if matched && modelOK && levelOK {
			return nil
		}
	}
	if !modelOK || !levelOK {
		return fmt.Errorf("%w: 自动接力的模型和思考等级须与本条输入中的完整标识一致", ErrInvalid)
	}
	// 只点名模型时留在 OpenCode；跨客户端必须明确点名目标。
	if !matched && (named || client != "opencode" || worker.Model == "") {
		return fmt.Errorf("%w: 本条输入未指定该客户端，使用 OpenCode 新会话也可直接指定完整模型 ID", ErrInvalid)
	}
	return nil
}

func (a Authorization) automaticRelay() bool {
	return a.Source == AuthSourceNative && !a.SelectedSkill && !explicitRelay(a.Prompt)
}

func (task nativeTask) spec(autoResume bool) TaskSpec {
	spec := TaskSpec{ID: task.ID, Session: task.Session, Input: task.Input,
		Model: task.Model, ThinkingLevel: task.ThinkingLevel, Needs: slices.Clone(task.Needs)}
	if autoResume {
		spec.RetryLimit, spec.RetrySeconds = 2, 30
	}
	return spec
}

func checkImageHandoff(task nativeTask, origin nativeTask) error {
	if task.UseOriginImages && (task.Session == origin.Session || !slices.Contains(task.Needs, origin.ID)) {
		return fmt.Errorf("%w: 只有首次任务的直接下游新会话可以引用本条输入的图片", ErrInvalid)
	}
	return nil
}
