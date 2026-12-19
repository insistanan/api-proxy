package agentflow

import (
	"fmt"
	"regexp"
	"strings"
)

// 原生接力不接受脚本指定的画布、工作区或执行状态。
type nativeFollowup struct {
	Model string `json:"model"`
	Task  string `json:"task"`
}

// 只识别明确的顺序委派。模型前后不能有被截去的否定词，任务末尾的限制也必须保留。
var delegation = regexp.MustCompile(`(?i)(?:^|[，。；,;！!\n]|后)\s*(?:然后|之后|完成后|接着|最后|再)?\s*` +
	`(?:请?(?:让|由|交给|使用|用)|then\s+(?:have|use|ask)\s+)\s*(?:opencode\s*的?\s*)?\x60?` +
	`([a-z0-9_.-]+/[a-z0-9_.-]+(?:[/:][a-z0-9_.-]+)*)`)
var delegationPrefix = regexp.MustCompile(`^\x60?\s*(?:模型)?来?(?:为我|帮我)?[：: \t]*$`)

func nativePlan(input *CreateRunInput, first Step, followups []nativeFollowup) (*Execution, error) {
	graph := buildSingleAgentGraph(input.Title, first.Client, first.Model, firstValue(first.ThinkingLevel, "default"), first.Workspace, input.Prompt)
	if len(followups) == 0 {
		input.Graph = &graph
		return &Execution{Steps: []Step{first}}, nil
	}
	if len(followups) > MaxFlowNodes-3 || len(input.Prompt) > MaxContentBytes {
		return nil, fmt.Errorf("%w: 接力任务过多或提示词过长", ErrInvalid)
	}
	matches := delegation.FindAllStringSubmatchIndex(input.Prompt, len(followups)+1)
	if len(matches) != len(followups) {
		return nil, fmt.Errorf("%w: 请按“完成后让 provider/model 执行任务”的格式明确指定每一步接力", ErrInvalid)
	}
	previous := first.NodeID
	for i, next := range followups {
		match := matches[i]
		if input.Prompt[match[2]:match[3]] != next.Model {
			return nil, fmt.Errorf("%w: 第 %d 步接力模型与用户指定的完整 ID 或顺序不符", ErrInvalid, i+1)
		}
		end := len(input.Prompt)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		clause := strings.Trim(input.Prompt[match[3]:end], " \t\r\n。；;！!")
		task := strings.Trim(next.Task, " \t\r\n。；;！!")
		prefix, found := strings.CutSuffix(clause, task)
		if task == "" || !found || !delegationPrefix.MatchString(prefix) {
			return nil, fmt.Errorf("%w: 第 %d 步接力须保留该模型之后的完整任务原文和限制", ErrInvalid, i+1)
		}
		id := fmt.Sprintf("task-%d", i+2)
		graph.Nodes = append(graph.Nodes, FlowNode{ID: id, Kind: NodeKindTask, X: float64(700 + 380*(i+1)), Y: 96,
			Title: fmt.Sprintf("接力任务 %d", i+1), Content: next.Task, Model: next.Model, ThinkingLevel: DefaultThinkingLevel})
		graph.Edges = append(graph.Edges, FlowEdge{Source: first.Agent, Target: id, Kind: EdgeKindBind},
			FlowEdge{Source: previous, Target: id, Kind: EdgeKindFlow})
		previous = id
	}
	// 客户端已由 resolve 核验；复用画布的绑定、工作区与依赖校验，首步只监督，不再投递。
	plan, err := compilePlan(graph, []InstalledAgent{{ID: first.Client, Installed: true, Managed: true}})
	if err != nil {
		return nil, err
	}
	first.Workspace = plan.Steps[0].Workspace
	plan.Steps[0] = first
	input.Graph = &graph
	return &plan, nil
}
