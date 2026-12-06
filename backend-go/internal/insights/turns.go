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
}

type Transcript struct {
	Turns        []Turn
	MessageCount int
	ContextReset bool
}

func BuildTranscript(messages []Message) Transcript {
	result := Transcript{Turns: []Turn{}, MessageCount: len(messages)}
	pending := []FilteredContent{}
	for _, message := range messages {
		if message.Role == "user" {
			text := []string{}
			filtered := []FilteredContent{}
			images := 0
			for _, block := range message.Blocks {
				switch block.Kind {
				case "text":
					clean := FilterUserInput(block.Text)
					if clean.Text != "" {
						text = append(text, clean.Text)
					}
					filtered = append(filtered, clean.Filtered...)
					result.ContextReset = result.ContextReset || clean.ContextReset
				case "image":
					images++
				}
			}
			if len(text) == 0 {
				pending = append(pending, filtered...)
				continue
			}
			for range images {
				text = append(text, "[图片]")
			}
			user := strings.TrimSpace(strings.Join(text, "\n"))
			result.Turns = append(result.Turns, Turn{
				UserText: user, UserHash: fmt.Sprintf("%x", sha256.Sum256([]byte(user))),
				ToolNames: []string{}, Filtered: append(append([]FilteredContent{}, pending...), filtered...),
			})
			pending = nil
			continue
		}
		if message.Role != "assistant" || len(result.Turns) == 0 {
			continue
		}
		turn := &result.Turns[len(result.Turns)-1]
		for _, block := range message.Blocks {
			switch block.Kind {
			case "text":
				if turn.AssistantText != "" {
					turn.AssistantText += "\n"
				}
				turn.AssistantText += block.Text
			case "tool_call":
				if block.Name != "" && !slices.Contains(turn.ToolNames, block.Name) {
					turn.ToolNames = append(turn.ToolNames, block.Name)
				}
			}
		}
	}
	if len(result.Turns) > 0 {
		last := &result.Turns[len(result.Turns)-1]
		last.Filtered = append(last.Filtered, pending...)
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
