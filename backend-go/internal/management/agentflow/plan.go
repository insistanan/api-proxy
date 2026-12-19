package agentflow

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Step 是运行快照中的任务绑定。同一张智能体卡片在同一工作区复用一条会话。
type Step struct {
	NodeID         string           `json:"nodeId"`
	Agent          string           `json:"agent"`
	Client         string           `json:"client"`
	Model          string           `json:"model"`
	ThinkingLevel  string           `json:"thinkingLevel"`
	Workspace      string           `json:"workspace"`
	Needs          []string         `json:"needs,omitempty"`
	SessionID      string           `json:"sessionId,omitempty"`
	MessageID      string           `json:"messageId,omitempty"`
	Takeover       string           `json:"takeover,omitempty"`
	Turn           string           `json:"turn,omitempty"`
	Status         string           `json:"status"`
	Intent         string           `json:"intent,omitempty"`
	Progress       string           `json:"progress,omitempty"`
	Reason         string           `json:"reason,omitempty"`
	Delivery       string           `json:"delivery,omitempty"`
	MissingImages  int              `json:"missingImages,omitempty"`
	Decision       *DecisionPayload `json:"decision,omitempty"`
	Retries        int              `json:"retries"`
	RetryAt        int64            `json:"retryAt,omitempty"`
	Input          string           `json:"input,omitempty"`
	Sent           bool             `json:"sent"`
	ChangeModel    bool             `json:"changeModel,omitempty"`
	ChangeThinking bool             `json:"changeThinking,omitempty"`
	RequestedModel string           `json:"requestedModel,omitempty"`
	GroupPaused    bool             `json:"groupPaused,omitempty"`
}

// Execution 只由 Go 调度器推进。Skill 只登记当前轮次的原生状态和业务反馈。
type Execution struct {
	Steps   []Step `json:"steps"`
	Control string `json:"control,omitempty"`
}

func (e *Execution) step(id string) *Step {
	for i := range e.Steps {
		if e.Steps[i].NodeID == id {
			return &e.Steps[i]
		}
	}
	return nil
}

func (g FlowInput) node(id string) FlowNode {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n
		}
	}
	return FlowNode{}
}

func compilePlan(g FlowInput, agents []InstalledAgent) (Execution, error) {
	var plan Execution
	invalid := func(msg string) (Execution, error) { return Execution{}, fmt.Errorf("%w: %s", ErrInvalid, msg) }
	bindings, spaces := map[string]FlowNode{}, map[string]FlowNode{}
	for _, edge := range g.Edges {
		a, b := g.node(edge.Source), g.node(edge.Target)
		switch {
		case edge.Kind == EdgeKindBind && a.Kind == NodeKindAgent && b.Kind == NodeKindTask:
			if bindings[b.ID].ID != "" {
				return invalid("每个任务只能绑定一个智能体")
			}
			bindings[b.ID] = a
		case edge.Kind == EdgeKindBind && a.Kind == NodeKindWorkspace && (b.Kind == NodeKindAgent || b.Kind == NodeKindTask):
			if spaces[b.ID].ID != "" {
				return invalid("同一张卡片只能绑定一个工作区")
			}
			spaces[b.ID] = a
		case edge.Kind == EdgeKindFlow && a.Kind == NodeKindTask && (b.Kind == NodeKindTask || b.Kind == NodeKindAgent):
		default:
			return invalid("连线方向或类型无效")
		}
	}
	for _, n := range g.Nodes {
		if n.Kind != NodeKindTask {
			continue
		}
		a := bindings[n.ID]
		if a.ID == "" || strings.TrimSpace(n.Content) == "" {
			return invalid("请为每个任务绑定智能体并填写提示词")
		}
		idx := slices.IndexFunc(agents, func(v InstalledAgent) bool { return v.ID == a.AgentID })
		if idx < 0 || !agents[idx].Installed {
			return invalid("未检测到所选客户端，请先安装并重新检测")
		}
		if !agents[idx].Managed {
			return invalid(firstValue(agents[idx].SkillError, "所选客户端不可调度，请查看检测详情"))
		}
		ws := spaces[n.ID]
		if ws.ID == "" {
			ws = spaces[a.ID]
		}
		path := strings.TrimSpace(ws.WorkspacePath)
		if ws.ID == "" {
			var err error
			path, err = os.UserHomeDir()
			if err != nil {
				return Execution{}, err
			}
		}
		if stat, err := os.Stat(path); !filepath.IsAbs(path) || err != nil || !stat.IsDir() {
			return invalid("工作区须为网关电脑上可访问的绝对目录")
		}
		model := firstValue(n.Model, a.Model, agents[idx].DefaultModel)
		step := Step{NodeID: n.ID, Agent: a.ID, Client: a.AgentID, Workspace: filepath.Clean(path),
			Model: model, ThinkingLevel: firstValue(n.ThinkingLevel, a.ThinkingLevel, DefaultThinkingLevel), Status: "pending"}
		for _, edge := range g.Edges {
			if edge.Kind == EdgeKindFlow && (edge.Target == n.ID || edge.Target == a.ID) && !slices.Contains(step.Needs, edge.Source) {
				step.Needs = append(step.Needs, edge.Source)
			}
		}
		plan.Steps = append(plan.Steps, step)
	}
	if len(plan.Steps) == 0 {
		return invalid("请添加任务")
	}
	// 同卡片多个任务按拓扑序串行，只有显式连线传递交付内容。
	ready := map[string]bool{}
	var ordered []Step
	for len(ordered) < len(plan.Steps) {
		before := len(ordered)
		for _, step := range plan.Steps {
			if ready[step.NodeID] || slices.ContainsFunc(step.Needs, func(id string) bool { return !ready[id] }) {
				continue
			}
			ordered = append(ordered, step)
			ready[step.NodeID] = true
		}
		if len(ordered) == before {
			return invalid("任务存在循环依赖，请检查产出连线")
		}
	}
	// 只要求每条新会话有起始模型。后续任务在实际派发时继承最近一次已投递的模型。
	seen := make(map[[2]string]bool)
	for _, step := range ordered {
		key := [2]string{step.Agent, step.Workspace}
		if !seen[key] && step.Model == "" {
			return invalid("未检测到默认模型，请为每条会话的首个任务填写模型 ID")
		}
		seen[key] = true
	}
	plan.Steps = ordered
	return plan, nil
}

func firstValue(values ...string) string {
	for _, value := range values {
		if text := strings.TrimSpace(value); text != "" {
			return text
		}
	}
	return ""
}
