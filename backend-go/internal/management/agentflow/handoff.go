package agentflow

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// handoff 只描述任务，不接受来源、授权、原生标识或任意依赖。
type handoff struct {
	Client           string `json:"client,omitempty"`
	Model            string `json:"model,omitempty"`
	ThinkingLevel    string `json:"thinkingLevel,omitempty"`
	Brief            string `json:"brief"`
	RegistrationOnly bool   `json:"registrationOnly,omitempty"`
	ReturnToOrigin   bool   `json:"returnToOrigin,omitempty"`
	UseOriginImages  bool   `json:"useOriginImages,omitempty"`
}

var (
	requiresOrigin = regexp.MustCompile(`(?i)先(?:分析|评审|设计|规划|确认|展示|给我|出方案)|(?:等|待|由|经)我(?:先)?确认|确认后再|after (?:my )?(?:confirmation|approval)`)
	reviewDenied   = regexp.MustCompile(`(?i)(?:不用|不要|不必|无需|禁止|不需要|别)(?:再|你|回原会话|回本会话|回来|进行|做|我)*验收|(?:不要|不用|无需|别)(?:再)?(?:回来|返回|回原会话)|\b(?:no|without) (?:review|return)\b`)
	reviewIntent   = regexp.MustCompile(`(?i)验收|回来|回到|回原|返回|交回|复核|复验|评分|检查结果|review|return|back to`)
	relayIntent    = regexp.MustCompile(`(?i)交给|交由|转交|接力|派发|委派|让\s*(?:opencode|codex|claude|pi|dsh|[a-z0-9_.-]+/)|安排|实施模型|新(?:开|建)?(?:一个)?(?:[a-z0-9 ]+)?(?:会话|对话)|开个会话|调用|分配给|\b(?:hand ?off|delegate|assign|dispatch|ask|new session)\b`)
	relayDenied    = regexp.MustCompile(`(?i)(?:不要|不许|不准|禁止|别|无需|不必|不能|不需要|仅讨论|只讨论|举例|示例|假如|如果)[^，。；\n]{0,16}(?:交给|交由|转交|接力|派发|委派|让|安排|新开|调用|分配)|仅讨论|只讨论|只是举例|不派发|不接力|(?:如何|怎么|能否|是否).{0,16}(?:派发|接力|交给|调用|让)|\b(?:do not|don't|never|example|how to)\b.{0,32}\b(?:hand ?off|delegate|dispatch|assign|ask)\b`)
)

func (h handoff) proposal(src nativeInput) (*nativeProposal, error) {
	if strings.HasPrefix(src.MessageID, managedMessagePrefix) || src.Client != "opencode" && !src.SelectedSkill {
		return nil, fmt.Errorf("%w: 请从已核验的原生用户输入显式选择编排技能", ErrInvalid)
	}
	if strings.TrimSpace(h.Brief) == "" || utf8.RuneCountInString(h.Brief) > 1200 || strings.ContainsRune(h.Brief, 0) {
		return nil, fmt.Errorf("%w: 接力提纲须为 1–1200 个字符，不能含空字符", ErrInvalid)
	}
	if h.Client == "" && !modelIDPattern.MatchString(h.Model) {
		return nil, fmt.Errorf("%w: 请指定目标客户端或完整的 OpenCode 模型 ID", ErrInvalid)
	}
	if relayDenied.MatchString(src.Prompt) || !relayIntent.MatchString(src.Prompt) {
		return nil, fmt.Errorf("%w: 请先确认用户明确要求派发本次任务", ErrInvalid)
	}
	if h.RegistrationOnly && requiresOrigin.MatchString(src.Prompt) {
		return nil, fmt.Errorf("%w: 需要先分析或确认，不能仅登记", ErrInvalid)
	}
	if h.ReturnToOrigin && (!reviewIntent.MatchString(src.Prompt) || reviewDenied.MatchString(src.Prompt)) {
		return nil, fmt.Errorf("%w: 请先确认用户要求回原会话验收", ErrInvalid)
	}
	start := "分析任务并交付关键决定、约束和验收依据；需要确认时提交 decision 等待。"
	if h.RegistrationOnly {
		start = "仅登记接力，结束本轮，不执行业务工作。"
	}
	worker := nativeTask{ID: "work", Session: "worker", Client: FirstNonEmpty(h.Client, "opencode"), Model: h.Model,
		ThinkingLevel: h.ThinkingLevel, Input: h.Brief, Needs: []string{"start"}, UseOriginImages: h.UseOriginImages}
	if src.SelectedSkill || explicitRelay(src.Prompt) {
		if err := verifyRelayTarget(src.Prompt, worker); err != nil {
			return nil, err
		}
	}
	p := &nativeProposal{Version: PlanVersion, Sessions: []string{"worker"}, RegistrationOnly: h.RegistrationOnly,
		Tasks: []nativeTask{{ID: "start", Session: "origin", Input: start}, worker}}
	if h.ReturnToOrigin {
		p.Tasks = append(p.Tasks, nativeTask{ID: "review", Session: "origin", Needs: []string{"work"}, Input: "回原会话对照原目标和实施交付核实验收，报告证据、偏差和未验证项。"})
	}
	return p, nil
}
