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
	DefaultThinkingLevel = "default"

	// MaxFlowNodes 单张编排画布最大节点数。
	MaxFlowNodes = 200
	// MaxFlowEdges 单张编排画布最大连线数。
	MaxFlowEdges = 1000
	// MaxContentBytes 单个任务节点提示词最大字节数。
	MaxContentBytes = 64 * 1024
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

// 受管轮次的标准事件。
const (
	EventSessionReady   = "session_ready"
	EventDeltaText      = "delta_text"
	EventDecisionNeeded = "decision_needed"
	EventCompleted      = "completed"
	EventFailed         = "failed"
	EventCancelled      = "cancelled"
)

// ChannelText 标记关键进展。
const ChannelText = "text"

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
// 驱动只负责创建会话、发送输入、观察目标轮次和请求中断，返回原生身份与事实，
// 不直接写入业务数据库。技能准入由装配层单独注入，查询与中断不依赖技能副本。
type AgentDriver interface {
	ID() string
	// Scope 返回稳定的原生实例范围，用于跨运行会话占用键；不能使用会变化的进程号。
	Scope() string
	Create(context.Context, CreateSessionRequest) (SessionIdentity, error)
	Send(context.Context, SendRequest) (SendReceipt, error)
	Observe(context.Context, ObserveRequest) (ObserveResult, error)
	Interrupt(context.Context, InterruptRequest) (InterruptResult, error)
}

// SkillGate 只检查当前客户端是否具备可派的已启用编排 Skill，不参与原生观察或中断。
type SkillGate func(context.Context, string) error

// DriverErrorKind 区分明确的入队前拒绝、已执行失败和结果未知。
type DriverErrorKind string

const (
	DriverRejected DriverErrorKind = "rejected"
	DriverFailed   DriverErrorKind = "failed"
	DriverUnknown  DriverErrorKind = "unknown"
)

// DriverError 由驱动返回，明确原生操作处于哪个阶段及结果是否可信。
type DriverError struct {
	Kind   DriverErrorKind
	Stage  string
	Reason string
}

func (e *DriverError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason != "" {
		return e.Reason
	}
	return "原生客户端操作失败"
}

func driverErrorKind(err error) DriverErrorKind {
	var driverErr *DriverError
	if errors.As(err, &driverErr) && driverErr.Kind != "" {
		return driverErr.Kind
	}
	return DriverUnknown
}

// RejectedError 返回入队前明确拒绝，调用方可据此确认输入未发送。
func RejectedError(stage, reason string) error {
	return &DriverError{Kind: DriverRejected, Stage: stage, Reason: reason}
}

// UnknownError 返回结果未知，调用方须核对原消息而不能直接重试。
func UnknownError(stage, reason string) error {
	return &DriverError{Kind: DriverUnknown, Stage: stage, Reason: reason}
}

// CreateSessionRequest 是创建新原生会话所需的最小参数。
type CreateSessionRequest struct {
	TurnID        string `json:"turnId"`
	RunID         string `json:"runId"`
	Title         string `json:"title"`
	Client        string `json:"client"`
	Workspace     string `json:"workspace"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
}

// SessionIdentity 是原生客户端确认创建后的会话身份与实际初始配置。
type SessionIdentity struct {
	SessionID     string `json:"sessionId"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

// SendRequest 携带一次发送的持久化身份、目标模型与本次任务输入。
type SendRequest struct {
	TurnID            string   `json:"turnId"`
	RunID             string   `json:"runId"`
	Title             string   `json:"title"`
	Client            string   `json:"client"`
	Workspace         string   `json:"workspace"`
	SessionID         string   `json:"sessionId"`
	MessageID         string   `json:"messageId"`
	PreviousMessageID string   `json:"previousMessageId,omitempty"`
	PreviousIdle      string   `json:"previousIdle,omitempty"`
	Model             string   `json:"model"`
	ThinkingLevel     string   `json:"thinkingLevel"`
	Prompt            string   `json:"prompt"`
	Images            []string `json:"images,omitempty"`
	KeepModel         bool     `json:"keepModel,omitempty"`
	Automatic         bool     `json:"automatic,omitempty"`
}

// SendReceipt 是原生发送接口的入队回执；它不等于已投递证据。
type SendReceipt struct {
	MessageID     string `json:"messageId"`
	Queued        bool   `json:"queued"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

// 原生观察状态。
const (
	ObserveConfig     = "config"
	ObserveQueued     = "queued"
	ObserveRunning    = "running"
	ObservePending    = "pending"
	ObserveEnded      = "ended"
	ObserveNotFound   = "not_found"
	ObserveSuperseded = "superseded"
	ObserveUnknown    = "unknown"
)

// 原生结束结果。
const (
	OutcomeSucceeded   = "succeeded"
	OutcomeFailed      = "failed"
	OutcomeInterrupted = "interrupted"
	OutcomeSuperseded  = "superseded"
)

// ObserveRequest 指定只读核对的目标轮次与已知边界。
type ObserveRequest struct {
	TurnID       string `json:"turnId"`
	RunID        string `json:"runId"`
	Client       string `json:"client"`
	Workspace    string `json:"workspace"`
	SessionID    string `json:"sessionId"`
	MessageID    string `json:"messageId"`
	PreviousIdle string `json:"previousIdle,omitempty"`
	Delivered    bool   `json:"delivered,omitempty"`
	InspectOnly  bool   `json:"inspectOnly,omitempty"`
	ConfigOnly   bool   `json:"configOnly,omitempty"`
}

// ObserveResult 是一次只读核对观察到的原生事实。
type ObserveResult struct {
	Delivery      string `json:"-"`
	State         string `json:"state"`
	Delivered     bool   `json:"delivered,omitempty"`
	EndOutcome    string `json:"endOutcome,omitempty"`
	Transient     bool   `json:"transient,omitempty"`
	EndIdle       string `json:"endIdle,omitempty"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// InterruptRequest 指定要撤回或中断的目标轮次和控制修订。
type InterruptRequest struct {
	TurnID       string `json:"turnId"`
	RunID        string `json:"runId"`
	Client       string `json:"client"`
	Workspace    string `json:"workspace"`
	SessionID    string `json:"sessionId"`
	MessageID    string `json:"messageId"`
	PreviousIdle string `json:"previousIdle,omitempty"`
	Action       string `json:"action"`
	Revision     int64  `json:"revision"`
}

// 中断回执状态。中断请求已受理仍需以观察到的原生结束标记为准。
const (
	InterruptRecalled     = "recalled"
	InterruptInterrupted  = "interrupted"
	InterruptAlreadyEnded = "already_ended"
)

// InterruptResult 是驱动处理中断请求后的原生回执。
type InterruptResult struct {
	Status string `json:"status"`
}

// AgentModelOption 表示客户端配置中可选的一个模型条目。
// ThinkingLevels 为 nil 表示静态能力未知，须由驱动在发送前核实；空列表表示不支持任何显式等级。
type AgentModelOption struct {
	ID             string   `json:"id"`
	Name           string   `json:"name,omitempty"`
	ThinkingLevels []string `json:"thinkingLevels"`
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
	Graph         *FlowInput `json:"graph,omitempty"`
	Execution     *Execution `json:"execution,omitempty"`
	Revision      int64      `json:"revision"`
	TaskCount     int        `json:"taskCount,omitempty"`
	DoneCount     int        `json:"doneCount,omitempty"`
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

// CreateRunInput 描述画布启动或原生接入时的运行快照。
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
