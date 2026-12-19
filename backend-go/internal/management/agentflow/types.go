package agentflow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultThinkingLevel 智能体卡片未显式选择思考等级时的默认值。
	DefaultThinkingLevel = "high"

	// MaxFlowNodes 单张编排画布最大节点数。
	MaxFlowNodes = 200
	// MaxFlowEdges 单张编排画布最大连线数。
	MaxFlowEdges = 1000
	// MaxContentBytes 单个任务节点提示词最大字节数。
	MaxContentBytes = 64 * 1024
	// MaxEventTextBytes 单条事件文本最大字节数。
	MaxEventTextBytes = 64 * 1024
)

// 节点实体类型：三类独立卡片逐个连线组成「结合」。
const (
	NodeKindAgent     = "agent"
	NodeKindTask      = "task"
	NodeKindWorkspace = "workspace"
)

// 连线类型：bind 用于把工作区/智能体/任务连成一个「结合」，flow 用于连接上下游「结合」。
const (
	EdgeKindBind = "bind"
	EdgeKindFlow = "flow"
)

// RunStatus 运行实例状态。
const (
	RunStatusRunning         = "running"
	RunStatusWaitingDecision = "waiting_decision"
	RunStatusCompleted       = "completed"
	RunStatusFailed          = "failed"
	RunStatusCancelled       = "cancelled"
)

// RunSource 运行实例来源。
const (
	RunSourceSkill = "skill"
	RunSourceWeb   = "web"
)

// 统一驱动接口输出的 6 类标准事件类型（failed 与 cancelled 共享终态错误语义）。
const (
	EventSessionReady   = "session_ready"
	EventDeltaText      = "delta_text"
	EventToolCall       = "tool_call"
	EventDecisionNeeded = "decision_needed"
	EventCompleted      = "completed"
	EventFailed         = "failed"
	EventCancelled      = "cancelled"
)

// 文本增量通道：正文或思考过程。
const (
	ChannelText     = "text"
	ChannelThinking = "thinking"
)

var (
	// ErrInvalid 表示输入参数不合法。
	ErrInvalid = errors.New("参数无效")
	// ErrNotFound 表示目标编排或运行记录不存在。
	ErrNotFound = errors.New("记录不存在")
	// ErrConflict 表示保存修订版本冲突。
	ErrConflict = errors.New("版本已过期，请刷新后重试")
)

var nodeIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// AgentDriver 定义网关编排内核面向各底层客户端的统一驱动接口。
// 操作仅启动监督脚本，最终结果由持久化轮次交付。Observe 不得重新发送输入。
type AgentDriver interface {
	ID() string
	Accepts(script string) bool
	Start(context.Context, TurnRequest) error
	Resume(context.Context, TurnRequest) error
	Cancel(context.Context, TurnRequest) error
	Observe(context.Context, TurnRequest) error
}

// TurnRequest 只传递已持久化的执行身份；对话和参数不出现在命令行。
type TurnRequest struct {
	ID                  string   `json:"id"`
	Title               string   `json:"title"`
	Workspace           string   `json:"workspace"`
	SessionID           string   `json:"session"`
	Previous            string   `json:"previous"` // 最近已投递的输入，用于续接或核对撤回边界；当前轮次的目标消息从运行库读取。
	Model               string   `json:"model"`
	Thinking            string   `json:"thinking"`
	Prompt              string   `json:"prompt"`
	Images              []string `json:"images"`
	AllowModelChange    bool     `json:"allowModelChange"`
	AllowThinkingChange bool     `json:"allowThinkingChange"`
	InspectOnly         bool     `json:"inspectOnly"`
	Revision            int64    `json:"revision"`
}

// AgentModelOption 表示客户端配置中可选的一个模型条目。
type AgentModelOption struct {
	ID             string   `json:"id"`
	Name           string   `json:"name,omitempty"`
	ThinkingLevels []string `json:"thinkingLevels,omitempty"`
}

// InstalledAgent 表示本机探测到的一个受支持智能体客户端及其可选模型信息。
type InstalledAgent struct {
	ID                   string             `json:"id"`
	DisplayName          string             `json:"displayName"`
	Installed            bool               `json:"installed"`
	Managed              bool               `json:"managed"`
	SkillError           string             `json:"skillError,omitempty"`
	Version              string             `json:"version,omitempty"`
	VersionError         string             `json:"versionError,omitempty"`
	ConfigError          string             `json:"configError,omitempty"`
	DefaultModel         string             `json:"defaultModel,omitempty"`
	DefaultThinkingLevel string             `json:"defaultThinkingLevel"`
	ThinkingLevels       []string           `json:"thinkingLevels"`
	Models               []AgentModelOption `json:"models"`
}

// FlowNode 表示智能体编排画布上的一个独立实体卡片（智能体 / 任务 / 工作区）。
type FlowNode struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	X             float64  `json:"x"`
	Y             float64  `json:"y"`
	Width         int      `json:"width,omitempty"`
	Height        int      `json:"height,omitempty"`
	Title         string   `json:"title,omitempty"`
	Content       string   `json:"content,omitempty"`
	AgentID       string   `json:"agentId,omitempty"`
	Model         string   `json:"model,omitempty"`
	ThinkingLevel string   `json:"thinkingLevel,omitempty"`
	WorkspacePath string   `json:"workspacePath,omitempty"`
	Images        []string `json:"images,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	RetryLimit    int      `json:"retryLimit,omitempty"`
	RetrySeconds  int      `json:"retrySeconds,omitempty"`
}

// FlowEdge 表示画布上两张卡片之间的连线。
type FlowEdge struct {
	ID     string `json:"id,omitempty"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind,omitempty"`
}

// FlowInput 表示保存编排定义时的完整画布输入。
type FlowInput struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Nodes       []FlowNode `json:"nodes"`
	Edges       []FlowEdge `json:"edges"`
}

// Flow 表示已持久化的智能体编排定义。
type Flow struct {
	FlowInput
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

// DecisionOption 表示 decision_needed 事件中的一个推荐选项（如 A1/B2/C3）。
type DecisionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Reason      string `json:"reason,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// DecisionPayload 表示子智能体提交的结构化决策请求。
type DecisionPayload struct {
	Question string           `json:"question"`
	Options  []DecisionOption `json:"options,omitempty"`
}

// UsageInfo 记录一次运行完成时的 Token 与耗时摘要。
type UsageInfo struct {
	InputTokens  int64 `json:"inputTokens,omitempty"`
	OutputTokens int64 `json:"outputTokens,omitempty"`
	DurationMs   int64 `json:"durationMs,omitempty"`
}

// RunEvent 表示标准事件流中的单条记录。
type RunEvent struct {
	ID         int64            `json:"id"`
	RunID      string           `json:"runId"`
	NodeID     string           `json:"nodeId,omitempty"`
	Type       string           `json:"type"`
	Channel    string           `json:"channel,omitempty"`
	Text       string           `json:"text,omitempty"`
	ToolName   string           `json:"toolName,omitempty"`
	ToolTarget string           `json:"toolTarget,omitempty"`
	SessionID  string           `json:"sessionId,omitempty"`
	Decision   *DecisionPayload `json:"decision,omitempty"`
	Usage      *UsageInfo       `json:"usage,omitempty"`
	CreatedAt  int64            `json:"createdAt"`
}

// Run 表示一次正在进行或已结束的编排运行实例（支持多个并发运行）。
type Run struct {
	ID            string     `json:"id"`
	FlowID        string     `json:"flowId,omitempty"`
	Title         string     `json:"title"`
	Source        string     `json:"source"`
	Status        string     `json:"status"`
	Client        string     `json:"client"`
	Model         string     `json:"model,omitempty"`
	ThinkingLevel string     `json:"thinkingLevel"`
	Workspace     string     `json:"workspace,omitempty"`
	Prompt        string     `json:"prompt,omitempty"`
	SessionID     string     `json:"sessionId,omitempty"`
	Summary       string     `json:"summary,omitempty"`
	Graph         FlowInput  `json:"graph"`
	Execution     *Execution `json:"execution,omitempty"`
	EventCount    int        `json:"eventCount"`
	CreatedAt     int64      `json:"createdAt"`
	UpdatedAt     int64      `json:"updatedAt"`
	CompletedAt   int64      `json:"completedAt,omitempty"`
}

// RunDetail 包含运行主记录及全部历史事件。
type RunDetail struct {
	Run    Run        `json:"run"`
	Events []RunEvent `json:"events"`
}

// CreateRunInput 是 Skill 或外部入口创建单智能体运行时的请求体。
type CreateRunInput struct {
	FlowID        string     `json:"flowId,omitempty"`
	Title         string     `json:"title"`
	Source        string     `json:"source,omitempty"`
	Client        string     `json:"client"`
	Model         string     `json:"model,omitempty"`
	ThinkingLevel string     `json:"thinkingLevel,omitempty"`
	Workspace     string     `json:"workspace,omitempty"`
	Prompt        string     `json:"prompt,omitempty"`
	SessionID     string     `json:"sessionId,omitempty"`
	Graph         *FlowInput `json:"graph,omitempty"`
}

// AppendEventInput 是追加单条标准事件的请求体。
type AppendEventInput struct {
	NodeID     string           `json:"nodeId,omitempty"`
	Type       string           `json:"type"`
	Channel    string           `json:"channel,omitempty"`
	Text       string           `json:"text,omitempty"`
	ToolName   string           `json:"toolName,omitempty"`
	ToolTarget string           `json:"toolTarget,omitempty"`
	SessionID  string           `json:"sessionId,omitempty"`
	Decision   *DecisionPayload `json:"decision,omitempty"`
	Usage      *UsageInfo       `json:"usage,omitempty"`
}

// StreamMessage 是通过 SSE 推送给管理台的统一封装。
type StreamMessage struct {
	Kind   string     `json:"kind"`
	Run    *Run       `json:"run,omitempty"`
	Event  *RunEvent  `json:"event,omitempty"`
	Events []RunEvent `json:"events,omitempty"`
	RunID  string     `json:"runId,omitempty"`
}

func (input *FlowInput) validate() error {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 200 || strings.ContainsAny(input.Name, "\r\n\x00") {
		return fmt.Errorf("%w: 编排名称须为 1–200 个字符且不能包含换行或空字符", ErrInvalid)
	}
	if utf8.RuneCountInString(input.Description) > 1000 || strings.ContainsRune(input.Description, 0) {
		return fmt.Errorf("%w: 编排说明不能超过 1000 个字符或包含空字符", ErrInvalid)
	}
	if len(input.Nodes) == 0 || len(input.Nodes) > MaxFlowNodes || len(input.Edges) > MaxFlowEdges {
		return fmt.Errorf("%w: 编排须包含 1–%d 个节点，最多 %d 条连线", ErrInvalid, MaxFlowNodes, MaxFlowEdges)
	}
	ids := make(map[string]bool, len(input.Nodes))
	for i := range input.Nodes {
		n := &input.Nodes[i]
		if !nodeIDPattern.MatchString(n.ID) || ids[n.ID] {
			return fmt.Errorf("%w: 节点 %d 标识无效或重复", ErrInvalid, i+1)
		}
		ids[n.ID] = true
		if err := validateNode(n, i+1); err != nil {
			return err
		}
	}
	if input.Edges == nil {
		input.Edges = []FlowEdge{}
	}
	seen := make(map[string]bool, len(input.Edges))
	for i := range input.Edges {
		e := &input.Edges[i]
		if e.Source == e.Target || !ids[e.Source] || !ids[e.Target] {
			return fmt.Errorf("%w: 第 %d 条连线须指向另一个已有节点", ErrInvalid, i+1)
		}
		if e.Kind == "" {
			e.Kind = EdgeKindBind
		}
		if e.Kind != EdgeKindBind && e.Kind != EdgeKindFlow {
			return fmt.Errorf("%w: 第 %d 条连线类型无效", ErrInvalid, i+1)
		}
		if e.ID == "" {
			e.ID = e.Source + ":" + e.Target
		}
		key := e.Source + "->" + e.Target
		if seen[key] {
			return fmt.Errorf("%w: 节点 %s 到 %s 存在重复连线", ErrInvalid, e.Source, e.Target)
		}
		seen[key] = true
	}
	return nil
}

func validateNode(n *FlowNode, index int) error {
	switch n.Kind {
	case NodeKindAgent, NodeKindTask, NodeKindWorkspace:
	default:
		return fmt.Errorf("%w: 节点 %d 类型无效", ErrInvalid, index)
	}
	if (n.Width != 0 && (n.Width < 200 || n.Width > 2048)) || (n.Height != 0 && (n.Height < 100 || n.Height > 2048)) {
		return fmt.Errorf("%w: 节点 %d 尺寸超出允许范围", ErrInvalid, index)
	}
	if utf8.RuneCountInString(n.Title) > 200 || strings.ContainsAny(n.Title, "\r\n\x00") {
		return fmt.Errorf("%w: 节点 %d 标题不能超过 200 个字符或包含换行、空字符", ErrInvalid, index)
	}
	if len(n.Content) > MaxContentBytes || strings.ContainsRune(n.Content, 0) {
		return fmt.Errorf("%w: 节点 %d 内容不能超过 64 KiB 或包含空字符", ErrInvalid, index)
	}
	if strings.ContainsAny(n.WorkspacePath, "\r\n\x00") || utf8.RuneCountInString(n.WorkspacePath) > 1000 {
		return fmt.Errorf("%w: 节点 %d 工作区路径无效", ErrInvalid, index)
	}
	if n.RetryLimit < 0 || n.RetryLimit > 5 || n.RetrySeconds < 0 || n.RetrySeconds > 3600 || (n.RetryLimit > 0 && n.RetrySeconds < 10) {
		return fmt.Errorf("%w: 自动继续最多 5 次，间隔 10–3600 秒", ErrInvalid)
	}
	if len(n.Images) > 8 || len(n.Paths) > 32 || len(n.Model) > 512 || len(n.ThinkingLevel) > 64 {
		return fmt.Errorf("%w: 任务附件数量或模型参数超出限制", ErrInvalid)
	}
	if n.Kind != NodeKindTask && (len(n.Images)+len(n.Paths) > 0 || n.RetryLimit != 0 || n.RetrySeconds != 0) {
		return fmt.Errorf("%w: 只有任务卡片可以设置附件和自动继续", ErrInvalid)
	}
	seen := make(map[string]bool, len(n.Images))
	for _, id := range n.Images {
		if !imageID.MatchString(id) || seen[id] {
			return fmt.Errorf("%w: 图片引用无效或重复", ErrInvalid)
		}
		seen[id] = true
	}
	for _, path := range n.Paths {
		if len(path) > 4096 || strings.ContainsAny(path, "\r\n\x00") {
			return fmt.Errorf("%w: 文件路径无效", ErrInvalid)
		}
	}
	if n.Kind == NodeKindAgent && strings.TrimSpace(n.ThinkingLevel) == "" {
		n.ThinkingLevel = DefaultThinkingLevel
	}
	return nil
}

func validateEventType(kind string) bool {
	switch kind {
	case EventSessionReady,
		EventDeltaText,
		EventToolCall,
		EventDecisionNeeded,
		EventCompleted,
		EventFailed,
		EventCancelled:
		return true
	default:
		return false
	}
}

func buildSingleAgentGraph(title, client, model, thinking, workspace, prompt string) FlowInput {
	wsLabel := strings.TrimSpace(workspace)
	if wsLabel == "" {
		wsLabel = "当前工作区"
	}
	taskTitle := strings.TrimSpace(title)
	if taskTitle == "" {
		taskTitle = "单智能体对话任务"
	}
	return FlowInput{
		Name: taskTitle,
		Nodes: []FlowNode{
			{
				ID:            "workspace-1",
				Kind:          NodeKindWorkspace,
				X:             40,
				Y:             120,
				Width:         260,
				Height:        136,
				Title:         "工作区",
				WorkspacePath: wsLabel,
			},
			{
				ID:            "agent-1",
				Kind:          NodeKindAgent,
				X:             360,
				Y:             104,
				Width:         280,
				Height:        184,
				Title:         "智能体",
				AgentID:       strings.TrimSpace(client),
				Model:         strings.TrimSpace(model),
				ThinkingLevel: thinking,
			},
			{
				ID:      "task-1",
				Kind:    NodeKindTask,
				X:       700,
				Y:       96,
				Width:   320,
				Height:  200,
				Title:   taskTitle,
				Content: prompt,
			},
		},
		Edges: []FlowEdge{
			{ID: "workspace-1:agent-1", Source: "workspace-1", Target: "agent-1", Kind: EdgeKindBind},
			{ID: "agent-1:task-1", Source: "agent-1", Target: "task-1", Kind: EdgeKindBind},
		},
	}
}
