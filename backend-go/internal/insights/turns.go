package insights

import (
	"crypto/sha256"
	"fmt"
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
