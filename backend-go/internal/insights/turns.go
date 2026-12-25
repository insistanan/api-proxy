package insights

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Turn struct {
	Number        int               `json:"number"`
	RequestID     string            `json:"requestId"`
	At            int64             `json:"at"`
	UserText      string            `json:"userText"`
	UserHash      string            `json:"-"`
	AssistantText string            `json:"assistantText"`
	ToolNames     []string          `json:"toolNames"`
	Filtered      []FilteredContent `json:"filtered"`
	Context       []ContextEvent    `json:"context,omitempty"`
	OmittedEvents int               `json:"omittedEvents,omitempty"`
}

type Transcript struct {
	Turns        []Turn
	MessageCount int
	ContextReset bool
}

func BuildTranscript(messages []Message) Transcript {
	result := Transcript{Turns: []Turn{}, MessageCount: len(messages)}
	pending := Turn{}
	current := func() *Turn {
		if len(result.Turns) == 0 {
			return &pending
		}
		return &result.Turns[len(result.Turns)-1]
	}
	for _, message := range messages {
		text := []string{}
		filtered := []FilteredContent{}
		environment := []ContextEvent{}
		if message.Role == "user" {
			for _, block := range message.Blocks {
				switch block.Kind {
				case "text":
					clean := FilterUserInput(block.Text)
					if clean.Text != "" {
						text = append(text, clean.Text)
					}
					filtered = append(filtered, clean.Filtered...)
					environment = append(environment, clean.Context...)
					result.ContextReset = result.ContextReset || clean.ContextReset
				case "image":
					text = append(text, "[图片内容未提供给分析模型]")
				}
			}
			if len(text) > 0 {
				user := strings.TrimSpace(strings.Join(text, "\n"))
				turn := Turn{At: message.At, UserText: user, UserHash: fmt.Sprintf("%x", sha256.Sum256([]byte(user))), ToolNames: []string{}}
				if len(result.Turns) == 0 {
					turn.Context, turn.OmittedEvents, turn.Filtered = pending.Context, pending.OmittedEvents, pending.Filtered
				}
				result.Turns = append(result.Turns, turn)
			}
			current().Filtered = append(current().Filtered, filtered...)
			for _, event := range environment {
				appendContext(current(), event)
			}
		}
		for _, block := range message.Blocks {
			event := ContextEvent{Role: message.Role, Kind: block.Kind, Text: block.Text, Name: block.Name, CallID: block.CallID, Error: block.Error, Model: message.Model}
			switch {
			case block.Kind == "thinking":
				continue
			case block.Kind == "tool_call" || block.Kind == "diff":
				event.Role = "assistant"
				if block.Name != "" && !slices.Contains(current().ToolNames, block.Name) {
					current().ToolNames = append(current().ToolNames, block.Name)
				}
			case block.Kind == "tool_result":
				event.Role = "tool"
			case message.Role == "assistant" && block.Kind == "text":
				if current().AssistantText != "" {
					current().AssistantText += "\n"
				}
				current().AssistantText += block.Text
			case message.Role == "system" || message.Role == "developer":
				event.Kind = "environment"
			case block.Kind == "notice":
				event.Role = "environment"
			default:
				continue
			}
			appendContext(current(), event)
		}
	}
	for i := range result.Turns {
		result.Turns[i].AssistantText = limitReply(result.Turns[i].AssistantText)
	}
	return result
}

// longestOverlap 用前缀函数找「已有序列后缀 = 新序列前缀」的最长重合，避免长对话的平方扫描。
func longestOverlap(stored, incoming []Turn) int {
	if len(stored) == 0 || len(incoming) == 0 {
		return 0
	}
	prefix := make([]int, len(incoming))
	for i, matched := 1, 0; i < len(incoming); i++ {
		for matched > 0 && incoming[i].UserHash != incoming[matched].UserHash {
			matched = prefix[matched-1]
		}
		if incoming[i].UserHash == incoming[matched].UserHash {
			matched++
		}
		prefix[i] = matched
	}
	matched := 0
	for _, turn := range stored {
		for matched > 0 && (matched == len(incoming) || turn.UserHash != incoming[matched].UserHash) {
			matched = prefix[matched-1]
		}
		if turn.UserHash == incoming[matched].UserHash {
			matched++
		}
	}
	return matched
}

func limitReply(text string) string {
	runes := []rune(text)
	if len(runes) <= 6000 {
		return text
	}
	keep := 2970
	return string(runes[:keep]) + fmt.Sprintf("\n…（省略 %d 字）…\n", len(runes)-keep*2) + string(runes[len(runes)-keep:])
}

type FilteredContent struct {
	Rule    string `json:"rule"`
	Preview string `json:"preview"`
}

type FilterResult struct {
	Text         string
	Filtered     []FilteredContent
	ContextReset bool
	Context      []ContextEvent
}

type inputRule struct {
	name    string
	prefix  string
	pattern *regexp.Regexp
	reset   bool
}

// 整块规则优先于片段规则，保留其来源标签；不会把工具结果中的文字重新解释为主人输入。
var inputRules = []inputRule{
	{name: "agents-md", prefix: "# AGENTS.md instructions"},
	{name: "agents-md", prefix: "Instructions from:"},
	{name: "system-update", pattern: injectedTag("system-update")},
	{name: "background-result", pattern: injectedTag("background-result")},
	{name: "conversation-checkpoint", pattern: injectedTag("conversation-checkpoint"), reset: true},
	{name: "permissions", prefix: "<permissions instructions>"},
	{name: "local-command-output", prefix: "Caveat: The messages below were generated by the user while running local commands"},
	{name: "local-command-output", prefix: "<local-command-stdout>"},
	{name: "local-command-output", prefix: "<local-command-stderr>"},
	{name: "compaction-continuation", prefix: "This session is being continued from a previous conversation", reset: true},
	{name: "interrupted", prefix: "[Request interrupted by user"},
	{name: "system-reminder", pattern: injectedTag("system-reminder")},
	{name: "environment-context", pattern: injectedTag("environment_context")},
	{name: "user-instructions", pattern: injectedTag("user_instructions")},
	{name: "local-command-output", pattern: injectedTag("local-command-stdout")},
	{name: "local-command-output", pattern: injectedTag("local-command-stderr")},
	{name: "turn-aborted", pattern: injectedTag("turn_aborted")},
}

func injectedTag(name string) *regexp.Regexp {
	// 日志截断时，未闭合的注入标签也删除到块末尾。
	return regexp.MustCompile(`(?s)<` + name + `(?:\s[^>]*)?>.*?(?:</` + name + `\s*>|$)`)
}

var commandName = regexp.MustCompile(`(?s)<command-name>\s*(.*?)\s*</command-name>`)
var commandArgs = regexp.MustCompile(`(?s)<command-args>\s*(.*?)\s*</command-args>`)
var commandMessage = regexp.MustCompile(`(?s)<command-message>.*?</command-message>`)

func FilterUserInput(text string) FilterResult {
	result := FilterResult{Filtered: []FilteredContent{}}
	for _, rule := range inputRules {
		if rule.prefix != "" {
			if strings.HasPrefix(strings.TrimSpace(text), rule.prefix) {
				result.Filtered = append(result.Filtered, FilteredContent{Rule: rule.name, Preview: firstRunes(text, 500)})
				result.Context = append(result.Context, ContextEvent{Role: "environment", Kind: rule.name, Text: text})
				result.ContextReset = rule.reset
				return result
			}
			continue
		}
		text = rule.pattern.ReplaceAllStringFunc(text, func(match string) string {
			result.Filtered = append(result.Filtered, FilteredContent{Rule: rule.name, Preview: firstRunes(match, 500)})
			result.Context = append(result.Context, ContextEvent{Role: "environment", Kind: rule.name, Text: match})
			result.ContextReset = result.ContextReset || rule.reset
			return ""
		})
	}
	if match := commandName.FindStringSubmatch(text); len(match) > 1 {
		command := strings.TrimSpace(match[1])
		if args := commandArgs.FindStringSubmatch(text); len(args) > 1 && strings.TrimSpace(args[1]) != "" {
			command += " " + strings.TrimSpace(args[1])
		}
		text = commandName.ReplaceAllStringFunc(text, func(string) string { return command })
		text = commandArgs.ReplaceAllString(text, "")
		text = commandMessage.ReplaceAllString(text, "")
	}
	result.Text = strings.TrimSpace(text)
	return result
}

func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}
