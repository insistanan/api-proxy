package agentflow

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	PlanVersion        = 1
	SessionKindCurrent = "current"
	SessionKindNew     = "new"
	AuthSourceCanvas   = "canvas"
	AuthSourceNative   = "native"
)

var (
	modelIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*/[a-zA-Z0-9][a-zA-Z0-9_.:/\[\]-]*$`)
	thinkingIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
)

// SessionSpec 固定首项配置。后续任务未指定模型时沿用客户端当前配置。
type SessionSpec struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Agent         string `json:"agent,omitempty"`
	Client        string `json:"client"`
	Workspace     string `json:"workspace"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
}

// TaskSpec 只保存明确的交付依赖，不把同会话的排队关系当作依赖。
type TaskSpec struct {
	ID            string   `json:"id"`
	Session       string   `json:"session"`
	Input         string   `json:"input"`
	Model         string   `json:"model,omitempty"`
	ThinkingLevel string   `json:"thinkingLevel,omitempty"`
	Needs         []string `json:"needs,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	Images        []string `json:"images,omitempty"`
	RetryLimit    int      `json:"retryLimit,omitempty"`
	RetrySeconds  int      `json:"retrySeconds,omitempty"`
	BriefMode     bool     `json:"briefMode,omitempty"`
}

// Authorization 由入口根据当前输入构造，不能由提案提供。
type Authorization struct {
	Source         string `json:"source"`
	Prompt         string `json:"prompt,omitempty"`
	InputSessionID string `json:"inputSessionId,omitempty"`
	InputMessageID string `json:"inputMessageId,omitempty"`
	SelectedSkill  bool   `json:"selectedSkill,omitempty"`
	AutoResume     bool   `json:"autoResume,omitempty"`
}

// Plan 是当前已提交的计划修订；Tasks 按稳定拓扑序排列。
type Plan struct {
	Version       int           `json:"version"`
	Title         string        `json:"title"`
	Origin        string        `json:"origin,omitempty"`
	Sessions      []SessionSpec `json:"sessions"`
	Tasks         []TaskSpec    `json:"tasks"`
	Authorization Authorization `json:"authorization"`
}

// Session 区分上次已投递的配置与客户端当前观察值。队列由计划重建，不另存可变副本。
type Session struct {
	ID                    string `json:"id"`
	Kind                  string `json:"kind"`
	Client                string `json:"client"`
	Scope                 string `json:"scope"`
	Workspace             string `json:"workspace"`
	NativeID              string `json:"nativeId,omitempty"`
	Model                 string `json:"model,omitempty"`
	ThinkingLevel         string `json:"thinkingLevel,omitempty"`
	ObservedModel         string `json:"observedModel,omitempty"`
	ObservedThinkingLevel string `json:"observedThinkingLevel,omitempty"`
	MessageID             string `json:"messageId,omitempty"`
	EndIdle               string `json:"endIdle,omitempty"`
	Turn                  string `json:"turn,omitempty"`
	Takeover              string `json:"takeover,omitempty"`
	queue                 []int
}

// Step 的 Sent 表示本任务曾投递；本次尝试的投递证据只读对应轮次。
type Step struct {
	NodeID           string           `json:"nodeId"`
	SessionKey       string           `json:"session"`
	Agent            string           `json:"agent"`
	Client           string           `json:"client"`
	Model            string           `json:"model"`
	ThinkingLevel    string           `json:"thinkingLevel"`
	Workspace        string           `json:"workspace"`
	Needs            []string         `json:"needs,omitempty"`
	SessionID        string           `json:"sessionId,omitempty"`
	MessageID        string           `json:"messageId,omitempty"`
	Takeover         string           `json:"takeover,omitempty"`
	Turn             string           `json:"turn,omitempty"`
	Status           string           `json:"status"`
	Intent           string           `json:"intent,omitempty"`
	Progress         string           `json:"progress,omitempty"`
	Reason           string           `json:"reason,omitempty"`
	Delivery         string           `json:"delivery,omitempty"`
	MissingImages    int              `json:"missingImages,omitempty"`
	Decision         *DecisionPayload `json:"decision,omitempty"`
	ControlRevision  int64            `json:"controlRevision"`
	DecisionID       string           `json:"decisionId,omitempty"`
	Phase            string           `json:"phase,omitempty"`
	Actions          []string         `json:"actions"`
	ModelCheck       bool             `json:"modelCheck,omitempty"`
	Retries          int              `json:"retries"`
	RetryAt          int64            `json:"retryAt,omitempty"`
	Recovery         string           `json:"recovery,omitempty"`
	DeliveryReminded bool             `json:"deliveryReminded,omitempty"`
	Input            string           `json:"input,omitempty"`
	InputImages      []string         `json:"inputImages,omitempty"`
	QueuedMessage    bool             `json:"queuedMessage,omitempty"`
	Sent             bool             `json:"sent"`
	RequestedModel   string           `json:"requestedModel,omitempty"`
	RequestedLevel   string           `json:"requestedLevel,omitempty"`
	InFlight         bool             `json:"inFlight,omitempty"`
	GroupPaused      bool             `json:"groupPaused,omitempty"`
	IntentRevision   int64            `json:"intentRevision,omitempty"`
}

// Execution 的索引随快照装载一次，派发不反查画布或历史任务。
type Execution struct {
	Plan            *Plan      `json:"plan"`
	ConfirmedDigest string     `json:"confirmedDigest"`
	PlanRevision    int64      `json:"planRevision"`
	Sessions        []*Session `json:"sessions"`
	Steps           []Step     `json:"steps"`
	Control         string     `json:"control,omitempty"`
	ControlRevision int64      `json:"controlRevision"`
	Actions         []string   `json:"actions"`
	sessionIndex    map[string]int
	taskIndex       map[string]int
}

func (e *Execution) index() error {
	if e.PlanRevision == 0 {
		e.PlanRevision = 1
	}
	if e.Plan == nil || e.Plan.Version != PlanVersion || len(e.Plan.Tasks) != len(e.Steps) || len(e.Plan.Sessions) != len(e.Sessions) || len(e.Steps) == 0 {
		return fmt.Errorf("%w: 执行计划或快照版本无效", ErrInvalid)
	}
	e.sessionIndex = make(map[string]int, len(e.Sessions))
	e.taskIndex = make(map[string]int, len(e.Steps))
	for i, session := range e.Sessions {
		spec := e.Plan.Sessions[i]
		if session == nil || session.ID != spec.ID || session.Kind != spec.Kind || session.Client != spec.Client || session.Workspace != spec.Workspace {
			return fmt.Errorf("%w: 会话与执行计划不符", ErrInvalid)
		}
		e.sessionIndex[spec.ID] = i
		session.queue = nil
	}
	for i, task := range e.Plan.Tasks {
		session := e.session(task.Session)
		step := &e.Steps[i]
		if session == nil || task.ID != step.NodeID || task.Session != step.SessionKey || !slices.Equal(step.Needs, task.Needs) {
			return fmt.Errorf("%w: 任务与执行计划不符", ErrInvalid)
		}
		e.taskIndex[task.ID] = i
		session.queue = append(session.queue, i)
	}
	return e.checkConfirmation()
}

func (e *Execution) step(id string) *Step {
	if i, ok := e.taskIndex[id]; ok {
		return &e.Steps[i]
	}
	return nil
}

func (e *Execution) session(id string) *Session {
	if i, ok := e.sessionIndex[id]; ok {
		return e.Sessions[i]
	}
	return nil
}

func (e *Execution) sessionSpec(id string) *SessionSpec {
	if i, ok := e.sessionIndex[id]; ok {
		return &e.Plan.Sessions[i]
	}
	return nil
}

func (e *Execution) taskSpec(id string) *TaskSpec {
	if i, ok := e.taskIndex[id]; ok {
		return &e.Plan.Tasks[i]
	}
	return nil
}

func (s *Session) bind(step *Step) {
	step.SessionKey, step.Client, step.Workspace = s.ID, s.Client, s.Workspace
	step.SessionID, step.Takeover = s.NativeID, s.Takeover
}

func digestOf(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (e *Execution) checkConfirmation() error {
	digest, err := digestOf(e.Plan)
	if err != nil {
		return err
	}
	if digest != e.ConfirmedDigest {
		return fmt.Errorf("%w: 计划已变化，请重新确认", ErrConflict)
	}
	return nil
}

func validateModelID(model string) error {
	if len(model) > 512 || !modelIDPattern.MatchString(model) {
		return fmt.Errorf("%w: 模型须为完整的 provider/model 标识", ErrInvalid)
	}
	return nil
}

func validateThinkingSpec(level string) error {
	if !thinkingIDPattern.MatchString(level) {
		return fmt.Errorf("%w: 思考等级无效：%s", ErrInvalid, level)
	}
	return nil
}

func checkModelCapability(model, level string, agent InstalledAgent) error {
	if err := validateThinkingSpec(level); err != nil {
		return err
	}
	// 默认模型由驱动在创建时解析，发送前仍须校验实际模型与档位。
	if model == "" {
		return nil
	}
	if err := validateModelID(model); err != nil {
		return err
	}
	i := slices.IndexFunc(agent.Models, func(m AgentModelOption) bool { return m.ID == model })
	if i < 0 {
		return fmt.Errorf("%w: 无法确认客户端提供模型 %s", ErrInvalid, model)
	}
	levels := agent.Models[i].ThinkingLevels
	if level != "default" && levels != nil && !slices.Contains(levels, level) {
		return fmt.Errorf("%w: 模型 %s 不支持思考等级 %s", ErrInvalid, model, level)
	}
	return nil
}

func validateWorkspacePath(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n\x00") {
		return fmt.Errorf("%w: 工作区须为绝对目录", ErrInvalid)
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.IsDir() {
		return fmt.Errorf("%w: 工作区须为网关电脑上可访问的目录", ErrInvalid)
	}
	return nil
}

func validateTaskInput(input string) error {
	if strings.TrimSpace(input) == "" || len(input) > MaxContentBytes || strings.ContainsRune(input, 0) || !utf8.ValidString(input) {
		return fmt.Errorf("%w: 任务内容不能为空、包含空字符或超过 64 KiB", ErrInvalid)
	}
	return nil
}

func orderTasks(tasks []TaskSpec) ([]TaskSpec, error) {
	if len(tasks) == 0 || len(tasks) > MaxFlowNodes {
		return nil, fmt.Errorf("%w: 计划须包含 1–%d 个任务", ErrInvalid, MaxFlowNodes)
	}
	index := make(map[string]int, len(tasks))
	for i := range tasks {
		id := tasks[i].ID
		if _, exists := index[id]; exists || !nodeIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%w: 第 %d 个任务标识无效或重复", ErrInvalid, i+1)
		}
		index[id] = i
	}
	// 用当前任务序号做去重标记。所有依赖都指向前项时，原序即稳定拓扑序。
	var seen [MaxFlowNodes]int
	edges, sorted := 0, true
	for i := range tasks {
		for _, need := range tasks[i].Needs {
			parent, ok := index[need]
			edges++
			if edges > MaxFlowEdges || !ok || parent == i || seen[parent] == i+1 {
				return nil, fmt.Errorf("%w: 任务 %s 的依赖无效、重复或超限", ErrInvalid, tasks[i].ID)
			}
			seen[parent] = i + 1
			sorted = sorted && parent < i
		}
	}
	if sorted {
		return tasks, nil
	}

	// 同会话按拓扑序排队。新解锁的低序号任务必须优先于已就绪的高序号任务，不能用 FIFO。
	var ready taskSet
	children := make([][]int, len(tasks))
	remaining := make([]int, len(tasks))
	for i := range tasks {
		remaining[i] = len(tasks[i].Needs)
		if remaining[i] == 0 {
			ready.add(i)
		}
		for _, need := range tasks[i].Needs {
			parent := index[need]
			children[parent] = append(children[parent], i)
		}
	}
	ordered := make([]TaskSpec, 0, len(tasks))
	for len(ordered) < len(tasks) {
		i := ready.popFirst()
		if i < 0 {
			return nil, fmt.Errorf("%w: 任务存在循环依赖，请检查产出连线", ErrInvalid)
		}
		ordered = append(ordered, tasks[i])
		for _, child := range children[i] {
			remaining[child]--
			if remaining[child] == 0 {
				ready.add(child)
			}
		}
	}
	return ordered, nil
}

// 200 个任务至多检查 4 个字，最低置位即最早的就绪任务。
type taskSet [(MaxFlowNodes + 63) / 64]uint64

func (s *taskSet) add(i int) {
	s[i/64] |= 1 << (i % 64)
}

func (s *taskSet) popFirst() int {
	for i, word := range s {
		if word != 0 {
			s[i] = word & (word - 1)
			return i*64 + bits.TrailingZeros64(word)
		}
	}
	return -1
}

func validateTask(task TaskSpec) error {
	if err := validateTaskInput(task.Input); err != nil {
		return err
	}
	if task.Model != "" {
		if err := validateModelID(task.Model); err != nil {
			return err
		}
	}
	if task.ThinkingLevel != "" {
		if err := validateThinkingSpec(task.ThinkingLevel); err != nil {
			return err
		}
	}
	if task.RetryLimit < 0 || task.RetryLimit > 5 || task.RetrySeconds < 0 || task.RetrySeconds > 3600 || (task.RetryLimit > 0 && task.RetrySeconds < 10) {
		return fmt.Errorf("%w: 自动继续最多 5 次，间隔 10–3600 秒", ErrInvalid)
	}
	if len(task.Paths) > 32 || len(task.Images) > 8 {
		return fmt.Errorf("%w: 参考路径或图片过多", ErrInvalid)
	}
	for _, path := range task.Paths {
		if strings.TrimSpace(path) == "" || len(path) > 4096 || strings.ContainsAny(path, "\r\n\x00") {
			return fmt.Errorf("%w: 文件路径无效", ErrInvalid)
		}
	}
	for i, id := range task.Images {
		if !imageID.MatchString(id) || slices.Contains(task.Images[:i], id) {
			return fmt.Errorf("%w: 图片引用无效或重复", ErrInvalid)
		}
	}
	return nil
}

func validatePlan(plan *Plan, native bool) error {
	if plan == nil || plan.Version != PlanVersion || len(plan.Sessions) == 0 || len(plan.Sessions) > MaxFlowNodes {
		return fmt.Errorf("%w: 计划版本或会话数量无效", ErrInvalid)
	}
	plan.Title = strings.TrimSpace(plan.Title)
	if plan.Title == "" || utf8.RuneCountInString(plan.Title) > 200 || strings.ContainsAny(plan.Title, "\r\n\x00") {
		return fmt.Errorf("%w: 任务标题须为 1–200 个字符且不能包含换行或空字符", ErrInvalid)
	}
	auth := plan.Authorization
	if native {
		if plan.Origin != "origin" || auth.Source != AuthSourceNative || auth.InputSessionID == "" || auth.InputMessageID == "" {
			return fmt.Errorf("%w: 缺少原生来源会话或输入", ErrInvalid)
		}
		if err := validateTaskInput(auth.Prompt); err != nil {
			return err
		}
	} else if plan.Origin != "" || auth != (Authorization{Source: AuthSourceCanvas}) {
		return fmt.Errorf("%w: 画布计划不能指定原生来源", ErrInvalid)
	}
	byID := make(map[string]*SessionSpec)
	for i := range plan.Sessions {
		spec := &plan.Sessions[i]
		kind := SessionKindNew
		if native && spec.ID == plan.Origin {
			kind = SessionKindCurrent
		}
		if !nodeIDPattern.MatchString(spec.ID) || byID[spec.ID] != nil || spec.Kind != kind || !nodeIDPattern.MatchString(spec.Client) {
			return fmt.Errorf("%w: 第 %d 条会话标识、来源或客户端无效", ErrInvalid, i+1)
		}
		spec.Workspace = filepath.Clean(spec.Workspace)
		if err := validateWorkspacePath(spec.Workspace); err != nil {
			return fmt.Errorf("会话 %s：%w", spec.ID, err)
		}
		byID[spec.ID] = spec
	}
	ordered, err := orderTasks(plan.Tasks)
	if err != nil {
		return err
	}
	if native {
		for i, task := range ordered {
			if task.ID != plan.Tasks[i].ID {
				return fmt.Errorf("%w: 原生计划须按依赖顺序列出任务，不能重排已确认的步骤", ErrInvalid)
			}
		}
	}
	plan.Tasks = ordered
	used := make(map[string]bool)
	for _, task := range ordered {
		spec := byID[task.Session]
		if spec == nil {
			return fmt.Errorf("%w: 任务 %s 引用了未定义会话", ErrInvalid, task.ID)
		}
		if err := validateTask(task); err != nil {
			return fmt.Errorf("任务 %s：%w", task.ID, err)
		}
		if !used[spec.ID] {
			spec.Model = FirstNonEmpty(task.Model, spec.Model)
			spec.ThinkingLevel = FirstNonEmpty(task.ThinkingLevel, spec.ThinkingLevel, "default")
			if (spec.Model != "" && validateModelID(spec.Model) != nil) || validateThinkingSpec(spec.ThinkingLevel) != nil {
				return fmt.Errorf("%w: 任务 %s 缺少有效的起始模型或思考等级", ErrInvalid, task.ID)
			}
			used[spec.ID] = true
		}
	}
	if len(used) != len(byID) {
		return fmt.Errorf("%w: 存在未绑定任务的会话", ErrInvalid)
	}
	return nil
}

func newExecution(plan *Plan, native bool) (*Execution, error) {
	if err := validatePlan(plan, native); err != nil {
		return nil, err
	}
	digest, err := digestOf(plan)
	if err != nil {
		return nil, err
	}
	e := &Execution{Plan: plan, ConfirmedDigest: digest}
	for _, spec := range plan.Sessions {
		e.Sessions = append(e.Sessions, &Session{ID: spec.ID, Kind: spec.Kind, Client: spec.Client, Workspace: spec.Workspace})
	}
	for _, task := range plan.Tasks {
		e.Steps = append(e.Steps, Step{NodeID: task.ID, SessionKey: task.Session, Needs: slices.Clone(task.Needs), Status: "pending"})
	}
	if err := e.index(); err != nil {
		return nil, err
	}
	for i, task := range plan.Tasks {
		session := e.session(task.Session)
		spec := e.sessionSpec(task.Session)
		step := &e.Steps[i]
		session.bind(step)
		step.Agent = FirstNonEmpty(spec.Agent, spec.ID)
		step.Model = FirstNonEmpty(task.Model, spec.Model)
		step.ThinkingLevel = FirstNonEmpty(task.ThinkingLevel, DefaultThinkingLevel)
		if session.queue[0] == i {
			step.ThinkingLevel = spec.ThinkingLevel
		}
	}
	return e, nil
}

// compileCanvasPlan 只接收已规范化的画布快照；任务级工作区优先，未绑定才使用主目录。
func compileCanvasPlan(g FlowInput, agents []InstalledAgent) (*Execution, error) {
	nodes := make(map[string]FlowNode, len(g.Nodes))
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	bindings, spaces := map[string]FlowNode{}, map[string]FlowNode{}
	for _, edge := range g.Edges {
		a, b := nodes[edge.Source], nodes[edge.Target]
		switch {
		case edge.Kind == EdgeKindBind && a.Kind == NodeKindAgent && b.Kind == NodeKindTask:
			if bindings[b.ID].ID != "" {
				return nil, fmt.Errorf("%w: 每个任务只能绑定一个智能体", ErrInvalid)
			}
			bindings[b.ID] = a
		case edge.Kind == EdgeKindBind && a.Kind == NodeKindWorkspace && (b.Kind == NodeKindAgent || b.Kind == NodeKindTask):
			if spaces[b.ID].ID != "" {
				return nil, fmt.Errorf("%w: 同一张卡片只能绑定一个工作区", ErrInvalid)
			}
			spaces[b.ID] = a
		case edge.Kind == EdgeKindFlow && a.Kind == NodeKindTask && (b.Kind == NodeKindTask || b.Kind == NodeKindAgent):
		default:
			return nil, fmt.Errorf("%w: 连线方向或类型无效", ErrInvalid)
		}
	}
	catalog := make(map[string]InstalledAgent)
	for _, agent := range agents {
		catalog[agent.ID] = agent
	}
	plan := &Plan{Version: PlanVersion, Title: g.Name, Authorization: Authorization{Source: AuthSourceCanvas}}
	byKey := map[[2]string]string{}
	for _, task := range g.Nodes {
		if task.Kind != NodeKindTask {
			continue
		}
		a := bindings[task.ID]
		if a.ID == "" {
			return nil, fmt.Errorf("%w: 任务 %s 未绑定智能体", ErrInvalid, task.ID)
		}
		agent := catalog[a.AgentID]
		if !agent.Installed || !agent.Managed || agent.SkillError != "" || agent.ConfigError != "" {
			return nil, fmt.Errorf("%w: 任务 %s：%s", ErrInvalid, task.ID, FirstNonEmpty(agent.SkillError, agent.ConfigError, "客户端未安装或不可调度"))
		}
		space, bound := spaces[task.ID]
		if !bound {
			space, bound = spaces[a.ID]
		}
		path := strings.TrimSpace(space.WorkspacePath)
		if !bound {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			path = home
		}
		path = filepath.Clean(path)
		key := [2]string{a.ID, path}
		if runtime.GOOS == "windows" {
			key[1] = strings.ToLower(path)
		}
		id := byKey[key]
		if id == "" {
			id = fmt.Sprintf("session-%d", len(plan.Sessions)+1)
			byKey[key] = id
			plan.Sessions = append(plan.Sessions, SessionSpec{ID: id, Kind: SessionKindNew, Agent: a.ID, Client: a.AgentID,
				Workspace: path, Model: strings.TrimSpace(a.Model), ThinkingLevel: a.ThinkingLevel})
		}
		spec := TaskSpec{ID: task.ID, Session: id, Input: task.Content, Model: strings.TrimSpace(task.Model),
			ThinkingLevel: strings.TrimSpace(task.ThinkingLevel), Paths: slices.Clone(task.Paths), Images: slices.Clone(task.Images),
			RetryLimit: task.RetryLimit, RetrySeconds: task.RetrySeconds}
		for _, edge := range g.Edges {
			if edge.Kind == EdgeKindFlow && (edge.Target == task.ID || edge.Target == a.ID) && !slices.Contains(spec.Needs, edge.Source) {
				spec.Needs = append(spec.Needs, edge.Source)
			}
		}
		plan.Tasks = append(plan.Tasks, spec)
	}
	exec, err := newExecution(plan, false)
	if err != nil {
		return nil, err
	}
	for _, session := range exec.Sessions {
		model := exec.sessionSpec(session.ID).Model
		for position, i := range session.queue {
			step := &exec.Steps[i]
			model = FirstNonEmpty(plan.Tasks[i].Model, model)
			step.Model = model
			requested := plan.Tasks[i].Model
			if position == 0 {
				requested = model
			}
			if err := checkModelCapability(requested, step.ThinkingLevel, catalog[step.Client]); err != nil {
				return nil, fmt.Errorf("任务 %s：%w", step.NodeID, err)
			}
		}
	}
	return exec, nil
}
