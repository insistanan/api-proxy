package insights

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

type Block struct {
	Kind string
	Text string
	Name string
}

type Message struct {
	Role   string
	Blocks []Block
}

// NormalizeTranscript 只保留对话角色与可识别的块；工具结果与思考在组装轮次时丢弃。
func NormalizeTranscript(apiType string, body []byte) ([]Message, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("会话请求正文不是有效 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil, fmt.Errorf("会话请求正文必须为 JSON 对象")
	}
	var source gjson.Result
	switch apiType {
	case "messages", "chat":
		source = root.Get("messages")
	case "responses":
		source = root.Get("input")
		if source.Type == gjson.String {
			return []Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: source.String()}}}}, nil
		}
	case "gemini":
		source = root.Get("contents")
	default:
		return nil, fmt.Errorf("不支持的会话协议: %s", apiType)
	}
	if !source.IsArray() {
		return nil, fmt.Errorf("%s 会话消息必须为数组", apiType)
	}
	messages := make([]Message, 0, len(source.Array()))
	for _, raw := range source.Array() {
		message, err := normalizeMessage(apiType, raw)
		if err != nil {
			return nil, err
		}
		if message.Role != "" && len(message.Blocks) > 0 {
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func normalizeMessage(apiType string, raw gjson.Result) (Message, error) {
	if !raw.IsObject() {
		return Message{}, fmt.Errorf("%s 会话消息必须为对象", apiType)
	}
	kind := raw.Get("type").String()
	if apiType == "responses" {
		switch kind {
		case "function_call", "custom_tool_call", "local_shell_call":
			name := raw.Get("name").String()
			if kind == "local_shell_call" {
				name = "local_shell"
			}
			return Message{Role: "assistant", Blocks: []Block{{Kind: "tool_call", Name: name}}}, nil
		case "reasoning":
			return Message{}, nil
		}
		if strings.HasSuffix(kind, "_output") {
			return Message{}, nil
		}
		if kind != "" && kind != "message" {
			return Message{}, nil
		}
	}
	role := raw.Get("role").String()
	if apiType == "gemini" {
		switch role {
		case "model":
			role = "assistant"
		case "":
			role = "user"
		}
	}
	if role != "user" && role != "assistant" {
		return Message{}, nil
	}
	content := raw.Get("content")
	if apiType == "gemini" {
		content = raw.Get("parts")
	}
	message := Message{Role: role}
	if content.Type == gjson.String {
		message.Blocks = append(message.Blocks, Block{Kind: "text", Text: content.String()})
	} else if content.IsArray() {
		for _, part := range content.Array() {
			block := normalizeBlock(apiType, part)
			if block.Kind != "" {
				message.Blocks = append(message.Blocks, block)
			}
		}
	} else if content.Exists() && content.Type != gjson.Null {
		return Message{}, fmt.Errorf("%s 消息正文必须为字符串或数组", apiType)
	}
	if apiType == "chat" && role == "assistant" {
		for _, call := range raw.Get("tool_calls").Array() {
			message.Blocks = append(message.Blocks, Block{Kind: "tool_call", Name: call.Get("function.name").String()})
		}
	}
	return message, nil
}

func normalizeBlock(apiType string, part gjson.Result) Block {
	if apiType == "gemini" {
		switch {
		case part.Get("thought").Bool():
			return Block{Kind: "thinking"}
		case part.Get("functionCall").Exists():
			return Block{Kind: "tool_call", Name: part.Get("functionCall.name").String()}
		case part.Get("functionResponse").Exists():
			return Block{Kind: "tool_result"}
		case part.Get("text").Type == gjson.String:
			return Block{Kind: "text", Text: part.Get("text").String()}
		case part.Get("inlineData").Exists(), part.Get("fileData").Exists():
			return Block{Kind: "image"}
		}
		return Block{}
	}
	switch part.Get("type").String() {
	case "text", "input_text", "output_text":
		return Block{Kind: "text", Text: part.Get("text").String()}
	case "image", "image_url", "input_image", "output_image":
		return Block{Kind: "image"}
	case "tool_use":
		return Block{Kind: "tool_call", Name: part.Get("name").String()}
	case "tool_result":
		return Block{Kind: "tool_result"}
	case "thinking", "redacted_thinking":
		return Block{Kind: "thinking"}
	default:
		return Block{}
	}
}
