package sensitive

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
)

// CommandMatch 描述一次可执行上下文中的危险命令命中。
type CommandMatch struct {
	Rule             string `json:"rule"`
	Command          string `json:"command"`
	Context          string `json:"context"`
	ToolName         string `json:"toolName,omitempty"`
	ExecutionContext string `json:"-"`
	Start            int    `json:"start"`
	End              int    `json:"end"`
}

// CommandIdentity 保留完整命令、工具与参数语义；参数、路径、引号或管道变化均不能复用授权。
func CommandIdentity(match CommandMatch) string {
	parts := []string{match.Context, match.ToolName, match.Command, match.ExecutionContext}
	return fmt.Sprintf("%x", sha256.Sum256(codec.MustMarshal(parts)))
}

// CmdDetector 对执行工具参数执行危险命令检测。
type CmdDetector struct {
	enabled bool
	rules   []commandRule
}

// NewCmdDetector 根据设置创建危险命令检测器。
func NewCmdDetector(settings config.DangerousCmdConfig) (*CmdDetector, error) {
	if err := validateCommandRules(settings.EnabledRules); err != nil {
		return nil, err
	}
	detector := &CmdDetector{enabled: settings.Enabled}
	if !settings.Enabled {
		return detector, nil
	}
	selected := make(map[string]struct{}, len(settings.EnabledRules))
	for _, rule := range settings.EnabledRules {
		selected[rule] = struct{}{}
	}
	for _, rule := range builtinCommandRules {
		if _, ok := selected[rule.name]; ok {
			detector.rules = append(detector.rules, rule)
		}
	}
	return detector, nil
}

// FindInToolArguments 保留无工具名的显式命令检测入口；网关应使用具名入口筛选执行工具。
func (d *CmdDetector) FindInToolArguments(value any) []CommandMatch {
	return d.findInToolArguments("", value)
}

// FindInNamedToolArguments 保留完整参数作为执行上下文，编辑/读取工具的文件内容不视为命令。
func (d *CmdDetector) FindInNamedToolArguments(toolName string, value any) []CommandMatch {
	if !IsExecutionTool(toolName) {
		return nil
	}
	return d.findInToolArguments(toolName, value)
}

func (d *CmdDetector) findInToolArguments(toolName string, value any) []CommandMatch {
	if d == nil || !d.enabled || len(d.rules) == 0 {
		return nil
	}
	return collectToolCommands(toolName, value, func(command string) []CommandMatch { return d.findInSegment(command, "tool", 0) })
}

func collectToolCommands(toolName string, value any, scan func(string) []CommandMatch) []CommandMatch {
	if encoded, ok := value.(string); ok {
		if strings.TrimSpace(encoded) == "" {
			encoded = "{}"
		}
		decoder := json.NewDecoder(strings.NewReader(encoded))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return []CommandMatch{{Rule: "invalid_tool_arguments", Context: "tool", ToolName: toolName}}
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			return []CommandMatch{{Rule: "invalid_tool_arguments", Context: "tool", ToolName: toolName}}
		}
		value = decoded
	}
	var matches []CommandMatch
	var walk func(any, bool)
	walk = func(current any, commandField bool) {
		switch typed := current.(type) {
		case string:
			if commandField {
				matches = append(matches, scan(typed)...)
			}
		case []any:
			for _, item := range typed {
				walk(item, commandField)
			}
		case map[string]any:
			if len(typed) == 1 {
				for key, val := range typed {
					walk(val, isCommandFieldKey(key))
				}
				return
			}
			for _, key := range slices.Sorted(maps.Keys(typed)) {
				walk(typed[key], isCommandFieldKey(key))
			}
		}
	}
	walk(value, true)
	if len(matches) == 0 {
		return nil
	}
	encodedContext, err := json.Marshal(value)
	if err != nil {
		return []CommandMatch{{Rule: "invalid_tool_arguments", Context: "tool", ToolName: toolName}}
	}
	executionContext := string(encodedContext)
	for index := range matches {
		matches[index].ToolName = toolName
		matches[index].ExecutionContext = executionContext
	}
	return matches
}

func isCommandFieldKey(key string) bool {
	switch strings.ToLower(key) {
	case "command", "commands", "cmd", "script", "shell_command", "shellcommand":
		return true
	default:
		return false
	}
}

// FindInRawToolInput 检查自定义工具的原始脚本，不把 shell 的花括号或引号当成 JSON。
func (d *CmdDetector) FindInRawToolInput(toolName, input string) []CommandMatch {
	if d == nil || !d.enabled || len(d.rules) == 0 || !IsExecutionTool(toolName) {
		return nil
	}
	matches := d.findInSegment(input, "tool", 0)
	executionContext := "raw_input:\n" + input
	for index := range matches {
		matches[index].ToolName = toolName
		// 前缀区分原始输入和函数参数，即使文本碰巧是合法 JSON 也不能共用授权。
		matches[index].ExecutionContext = executionContext
	}
	return matches
}

// IsExecutionTool 只识别已知的命令执行工具，避免把检索、编辑或未知工具的文本误当成命令。
// MCP 和函数命名空间只参与名称归一化，完整工具名仍保留在授权身份中。
func IsExecutionTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if index := strings.LastIndex(name, "__"); index >= 0 {
		name = name[index+2:]
	}
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	switch name {
	case "bash", "bash_tool", "shell", "shell_command", "shellcommand", "run_shell_command",
		"run_command", "exec_command", "execute_command", "terminal", "powershell", "cmd":
		return true
	default:
		return false
	}
}

func (d *CmdDetector) findInSegment(segment, context string, base int) []CommandMatch {
	var matches []CommandMatch
	lower := strings.ToLower(segment)
	for _, rule := range d.rules {
		if !rule.mayMatch(lower) {
			continue
		}
		// 完整上下文只需按规则审一次，避免重复命中让同一大脚本反复散列和排队。
		if index := rule.regex.FindStringIndex(segment); index != nil {
			matches = append(matches, CommandMatch{
				Rule:    rule.name,
				Command: segment,
				Context: context,
				Start:   base + index[0],
				End:     base + index[1],
			})
		}
	}
	if len(matches) > 1 {
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].Start != matches[j].Start {
				return matches[i].Start < matches[j].Start
			}
			return matches[i].End < matches[j].End
		})
	}
	return matches
}

func validateCommandRules(rules []string) error {
	allowed := make(map[string]struct{}, len(builtinCommandRules))
	for _, rule := range builtinCommandRules {
		allowed[rule.name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if strings.TrimSpace(rule) == "" {
			return fmt.Errorf("危险命令规则名不能为空")
		}
		if _, ok := allowed[rule]; !ok {
			return fmt.Errorf("不支持的危险命令规则 %q", rule)
		}
		if _, ok := seen[rule]; ok {
			return fmt.Errorf("危险命令规则 %q 重复", rule)
		}
		seen[rule] = struct{}{}
	}
	return nil
}
