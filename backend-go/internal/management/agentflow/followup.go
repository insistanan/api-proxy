package agentflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// nativeProposal 只允许逻辑会话和任务。来源身份、工作区和首轮配置由原生读取方提供。
type nativeProposal struct {
	RegistrationOnly bool         `json:"registrationOnly,omitempty"`
	Version          int          `json:"version"`
	Sessions         []string     `json:"sessions"`
	Tasks            []nativeTask `json:"tasks"`
}

type nativeTask struct {
	ID              string   `json:"id"`
	Session         string   `json:"session"`
	Client          string   `json:"client,omitempty"`
	Input           string   `json:"input"`
	Model           string   `json:"model"`
	ThinkingLevel   string   `json:"thinkingLevel"`
	Needs           []string `json:"needs"`
	UseOriginImages bool     `json:"useOriginImages,omitempty"`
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

// 允许自然语言由智能体生成结构化计划，也兼容用户直接给出完整 JSON 计划并逐项核对。
func verifyProposal(source nativeInput, proposal *nativeProposal) error {
	body := strings.TrimSpace(source.Prompt)
	if explicitRelay(body) {
		body = strings.TrimSpace(strings.TrimPrefix(body, "@agent-orchestration"))
	} else if !source.SelectedSkill && !naturalRelay(source, proposal) {
		return fmt.Errorf("%w: 本条输入未授权该接力计划，请选择编排技能或使用 @agent-orchestration", ErrInvalid)
	}
	if err := validateTaskInput(body); err != nil {
		return err
	}
	// 只有完整的计划对象进入逐项核对；粘贴报错 JSON 后附自然语言仍是普通任务。
	var envelope struct{ Tasks, Sessions json.RawMessage }
	if json.Unmarshal([]byte(body), &envelope) != nil || envelope.Tasks == nil && envelope.Sessions == nil {
		if proposal == nil {
			return nil
		}
		if proposal.Version != PlanVersion || len(proposal.Tasks) == 0 {
			return fmt.Errorf("%w: 计划版本或任务列表无效", ErrInvalid)
		}
		return nil
	}
	var authorized nativeProposal
	if err := DecodeRequest([]byte(body), &authorized); err != nil {
		return fmt.Errorf("%w: 未能核对本条输入中的完整计划，请先确认会话、任务全文、依赖、模型和思考等级", ErrInvalid)
	}
	if proposal == nil || authorized.Version != PlanVersion || proposal.Version != authorized.Version ||
		proposal.RegistrationOnly != authorized.RegistrationOnly ||
		!slices.Equal(proposal.Sessions, authorized.Sessions) || len(authorized.Tasks) == 0 || len(proposal.Tasks) != len(authorized.Tasks) {
		return fmt.Errorf("%w: 计划版本、会话或任务数量与本条输入不符", ErrInvalid)
	}
	for i, task := range proposal.Tasks {
		want := authorized.Tasks[i]
		if task.ID != want.ID || task.Session != want.Session || task.Client != want.Client || task.Model != want.Model || task.ThinkingLevel != want.ThinkingLevel ||
			task.Input != want.Input || task.UseOriginImages != want.UseOriginImages || !slices.Equal(task.Needs, want.Needs) {
			return fmt.Errorf("%w: 第 %d 项与本条输入授权的任务不符", ErrInvalid, i+1)
		}
	}
	return nil
}

// compileNativePlan 从已核对的本条输入生成计划，首项的轮次事实不由提案填写。
func compileNativePlan(ctx context.Context, source nativeInput, title, turnID string, proposal *nativeProposal) (*Execution, error) {
	if err := verifyProposal(source, proposal); err != nil {
		return nil, err
	}
	if proposal != nil && len(proposal.Tasks) > 1 {
		if err := source.loadTaskCapabilities(ctx, proposal.Tasks[1:]); err != nil {
			return nil, err
		}
	}
	origin := SessionSpec{ID: "origin", Kind: SessionKindCurrent, Client: source.Client, Workspace: source.Workspace,
		Model: source.Model, ThinkingLevel: source.ThinkingLevel}
	plan := &Plan{
		Version: PlanVersion, Title: title, Origin: origin.ID, Sessions: []SessionSpec{origin},
		Authorization: Authorization{Source: AuthSourceNative, Prompt: source.Prompt, SelectedSkill: source.SelectedSkill,
			InputSessionID: source.SessionID, InputMessageID: source.MessageID, AutoResume: source.Policy.AutoResume},
	}
	if proposal == nil {
		plan.Tasks = []TaskSpec{{ID: "task-1", Session: origin.ID, Input: source.Prompt, Model: source.Model, ThinkingLevel: source.ThinkingLevel}}
	} else {
		if err := addNativeTasks(plan, source, proposal); err != nil {
			return nil, err
		}
	}
	for i, task := range plan.Tasks {
		if (i == 0 && task.Session != plan.Origin) || (i > 0 && len(task.Needs) == 0) {
			return nil, fmt.Errorf("%w: 原生计划须由当前轮次唯一发起", ErrInvalid)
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
	if proposal != nil && proposal.RegistrationOnly {
		if len(proposal.Tasks) < 2 || proposal.Tasks[1].Session == origin.ID {
			return nil, fmt.Errorf("%w: 仅登记模式须从新会话开始执行后续任务", ErrInvalid)
		}
		// 首项交付与登记同事务写入；不能提前标记原生轮次结束。
		step.Delivery = "接力计划已登记。"
	}
	return exec, nil
}

func addNativeTasks(plan *Plan, source nativeInput, proposal *nativeProposal) error {
	if len(proposal.Sessions) >= MaxFlowNodes || len(proposal.Tasks) > MaxFlowNodes {
		return fmt.Errorf("%w: 计划超出会话或任务上限", ErrInvalid)
	}
	sessionClients := map[string]string{plan.Origin: source.Client}
	for _, task := range proposal.Tasks {
		client := strings.TrimSpace(task.Client)
		if client == "" {
			continue
		}
		if prev, ok := sessionClients[task.Session]; ok && prev != client {
			return fmt.Errorf("%w: 同一会话 %s 不能混用不同客户端", ErrInvalid, task.Session)
		}
		sessionClients[task.Session] = client
	}
	for _, id := range proposal.Sessions {
		if !nodeIDPattern.MatchString(id) || id == plan.Origin {
			return fmt.Errorf("%w: 新会话标识无效", ErrInvalid)
		}
		client := sessionClients[id]
		if client == "" {
			client = source.Client
		}
		plan.Sessions = append(plan.Sessions, SessionSpec{ID: id, Kind: SessionKindNew, Client: client, Workspace: source.Workspace})
	}
	for i, task := range proposal.Tasks {
		model := strings.TrimSpace(task.Model)
		level := strings.TrimSpace(task.ThinkingLevel)
		client := strings.TrimSpace(task.Client)
		if client == "" {
			client = sessionClients[task.Session]
		}
		if client == "" {
			client = source.Client
		}
		if i == 0 {
			if model == "" {
				model = source.Model
			}
			if level == "" {
				level = source.ThinkingLevel
			}
			if task.Session != plan.Origin || client != source.Client || len(task.Needs) != 0 || model != source.Model || level != source.ThinkingLevel {
				return fmt.Errorf("%w: 首项必须匹配当前会话的原生输入和实际模型配置", ErrInvalid)
			}
		} else {
			caps := source.Capabilities
			if capByClient, ok := source.ClientCapabilities[client]; ok {
				caps = capByClient
			} else if client != source.Client {
				return fmt.Errorf("任务 %s：%w: 客户端 %s 不可用或未检测模型", task.ID, ErrInvalid, client)
			}
			if !caps.Installed || !caps.Managed || caps.SkillError != "" || caps.ConfigError != "" {
				return fmt.Errorf("任务 %s：%w: %s", task.ID, ErrInvalid, FirstNonEmpty(caps.SkillError, caps.ConfigError, "客户端未安装或不可调度"))
			}
			if err := checkModelCapability(model, FirstNonEmpty(level, "default"), caps); err != nil {
				return fmt.Errorf("任务 %s：%w", task.ID, err)
			}
		}
		if err := checkImageHandoff(task, proposal.Tasks[0]); err != nil {
			return err
		}
		task.Model, task.ThinkingLevel = model, level
		plan.Tasks = append(plan.Tasks, task.spec(i > 0 && plan.Authorization.AutoResume))
	}
	return nil
}
