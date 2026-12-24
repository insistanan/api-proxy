package agentflow

import (
	"fmt"
	"slices"
	"strings"
)

// RelayPolicy 由网关读取，不能由模型提案开启。
type RelayPolicy struct {
	NaturalRelay bool
	AutoResume   bool
	ShareImages  bool
}

func explicitRelay(prompt string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(prompt), "@agent-orchestration")
	return ok && (rest == "" || strings.ContainsAny(rest[:1], " \r\n\t"))
}

// 免点选是用户事先授予的有限规划权。语义由原生智能体判断，网关核对原文出处、目标与任务边界。
func naturalRelay(source nativeInput, p *nativeProposal) bool {
	if !source.Policy.NaturalRelay || source.Client != "opencode" || p == nil || len(p.Sessions) != 1 || len(p.Tasks) < 2 || len(p.Tasks) > 3 {
		return false
	}
	worker := p.Tasks[1]
	if worker.Session != p.Sessions[0] || !slices.Contains([]string{"opencode", "codex", "claude", "pi"}, worker.Client) {
		return false
	}
	if len(p.Tasks) == 3 && p.Tasks[2].Session != "origin" {
		return false
	}
	for i, task := range p.Tasks[1:] {
		if task.Model != "" || task.ThinkingLevel != "" || !slices.Equal(task.Needs, []string{p.Tasks[i].ID}) {
			return false
		}
	}
	// 仅核对目标标识，不能把 API 中的 pi 当作客户端。派发意图由智能体判断。
	names := strings.FieldsFunc(strings.ToLower(source.Prompt), func(r rune) bool {
		identifier := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_'
		return !identifier
	})
	return slices.Contains(names, worker.Client) || worker.Client == "claude" && slices.Contains(names, "claudecode")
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
