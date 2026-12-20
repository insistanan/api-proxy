package agentflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// nativeProposal 只允许逻辑会话和任务。来源身份、工作区和首轮配置由原生读取方提供。
type nativeProposal struct {
	Version  int          `json:"version"`
	Sessions []string     `json:"sessions"`
	Tasks    []nativeTask `json:"tasks"`
}

type nativeTask struct {
	ID            string   `json:"id"`
	Session       string   `json:"session"`
	Input         string   `json:"input"`
	Model         string   `json:"model"`
	ThinkingLevel string   `json:"thinkingLevel"`
	Needs         []string `json:"needs"`
}

// DecodeRequest 拒绝未知字段、重复键和多段 JSON。encoding/json 默认会合并重复字段。
func DecodeRequest(raw []byte, target any) error {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return fmt.Errorf("%w: 需要完整的 UTF-8 JSON", ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := checkKeys(dec, 0); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

func checkKeys(dec *json.Decoder, depth int) error {
	if depth > 32 {
		return fmt.Errorf("JSON 嵌套过深")
	}
	token, err := dec.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		keys := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := strings.ToLower(key.(string))
			if keys[name] {
				return fmt.Errorf("JSON 字段重复")
			}
			keys[name] = true
			if err := checkKeys(dec, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		if depth == 0 {
			return fmt.Errorf("需要 JSON 对象")
		}
		for dec.More() {
			if err := checkKeys(dec, depth+1); err != nil {
				return err
			}
		}
	default:
		if depth == 0 {
			return fmt.Errorf("需要 JSON 对象")
		}
		return nil
	}
	_, err = dec.Token()
	return err
}

func nativeBody(prompt string, selected bool) (string, error) {
	text := strings.TrimSpace(prompt)
	if rest, ok := strings.CutPrefix(text, "@agent-orchestration"); ok && (rest == "" || strings.ContainsAny(rest[:1], " \r\n\t")) {
		text = strings.TrimSpace(rest)
	} else if !selected {
		return "", fmt.Errorf("%w: 当前输入未明确选择智能体编排", ErrInvalid)
	}
	if err := validateTaskInput(text); err != nil {
		return "", err
	}
	return text, nil
}

// 自由文本只授权登记当前输入。没有可核实的确认通道时，不从中文句式、引用或模型名推导派发权。
func verifyProposal(source nativeInput, proposal *nativeProposal) error {
	body, err := nativeBody(source.Prompt, source.SelectedSkill)
	if err != nil {
		return err
	}
	if proposal == nil && !strings.HasPrefix(body, "{") {
		return nil
	}
	var authorized nativeProposal
	if err := DecodeRequest([]byte(body), &authorized); err != nil {
		return fmt.Errorf("%w: 未能核对本条输入中的完整计划，请先确认会话、任务全文、依赖、模型和思考等级", ErrInvalid)
	}
	if proposal == nil || authorized.Version != PlanVersion || proposal.Version != authorized.Version ||
		!slices.Equal(proposal.Sessions, authorized.Sessions) || len(authorized.Tasks) == 0 || len(proposal.Tasks) != len(authorized.Tasks) {
		return fmt.Errorf("%w: 计划版本、会话或任务数量与本条输入不符", ErrInvalid)
	}
	for i, task := range proposal.Tasks {
		want := authorized.Tasks[i]
		if task.ID != want.ID || task.Session != want.Session || task.Model != want.Model || task.ThinkingLevel != want.ThinkingLevel ||
			task.Input != want.Input || !slices.Equal(task.Needs, want.Needs) {
			return fmt.Errorf("%w: 第 %d 项与本条输入授权的任务不符", ErrInvalid, i+1)
		}
	}
	return nil
}

// compileNativePlan 从已核对的本条输入生成计划，首项的轮次事实不由提案填写。
func compileNativePlan(source nativeInput, title, turnID string, proposal *nativeProposal) (*Execution, error) {
	if err := verifyProposal(source, proposal); err != nil {
		return nil, err
	}
	origin := SessionSpec{ID: "origin", Kind: SessionKindCurrent, Client: source.Client, Workspace: source.Workspace,
		Model: source.Model, ThinkingLevel: source.ThinkingLevel}
	plan := &Plan{
		Version: PlanVersion, Title: title, Origin: origin.ID, Sessions: []SessionSpec{origin},
		Authorization: Authorization{Source: AuthSourceNative, Prompt: source.Prompt, SelectedSkill: source.SelectedSkill,
			InputSessionID: source.SessionID, InputMessageID: source.MessageID},
	}
	if proposal == nil {
		plan.Tasks = []TaskSpec{{ID: "task-1", Session: origin.ID, Input: source.Prompt, Model: source.Model, ThinkingLevel: source.ThinkingLevel}}
	} else {
		if err := addNativeTasks(plan, source, proposal); err != nil {
			return nil, err
		}
	}
	exec, err := newExecution(plan, true)
	if err != nil {
		return nil, err
	}
	session := exec.session(origin.ID)
	session.NativeID, session.MessageID, session.Turn = source.SessionID, source.MessageID, turnID
	session.Model, session.ThinkingLevel = source.Model, source.ThinkingLevel
	session.ObservedModel, session.ObservedThinkingLevel = source.Model, source.ThinkingLevel
	session.Takeover = takeoverCommand(source.Client, source.SessionID)
	step := &exec.Steps[0]
	session.bind(step)
	step.Sent, step.InFlight, step.MessageID, step.Turn, step.Status = true, true, source.MessageID, turnID, RunStatusRunning
	step.Phase = TurnDelivered
	return exec, nil
}

func addNativeTasks(plan *Plan, source nativeInput, proposal *nativeProposal) error {
	if len(proposal.Sessions) >= MaxFlowNodes || len(proposal.Tasks) > MaxFlowNodes {
		return fmt.Errorf("%w: 计划超出会话或任务上限", ErrInvalid)
	}
	for _, id := range proposal.Sessions {
		if !nodeIDPattern.MatchString(id) || id == plan.Origin {
			return fmt.Errorf("%w: 新会话标识无效", ErrInvalid)
		}
		plan.Sessions = append(plan.Sessions, SessionSpec{ID: id, Kind: SessionKindNew, Client: source.Client, Workspace: source.Workspace})
	}
	for i, task := range proposal.Tasks {
		if i == 0 && (task.Session != plan.Origin || len(task.Needs) != 0 || task.Model != source.Model || task.ThinkingLevel != source.ThinkingLevel) {
			return fmt.Errorf("%w: 首项必须匹配当前会话的原生输入和实际模型配置", ErrInvalid)
		}
		if i > 0 {
			if err := checkModelCapability(task.Model, task.ThinkingLevel, source.Capabilities); err != nil {
				return fmt.Errorf("任务 %s：%w", task.ID, err)
			}
		}
		plan.Tasks = append(plan.Tasks, TaskSpec{ID: task.ID, Session: task.Session, Input: task.Input,
			Model: task.Model, ThinkingLevel: task.ThinkingLevel, Needs: slices.Clone(task.Needs)})
	}
	return nil
}
