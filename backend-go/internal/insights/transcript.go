package insights

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

type Block struct {
	Kind   string
	Text   string
	Name   string
	CallID string
	Error  bool
}

type Message struct {
	Role   string
	Model  string
	At     int64
	Blocks []Block
}

// NormalizeTranscript 适配网关协议，保留执行证据；本地客户端历史由共享阅读器解析。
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
			messages := []Message{}
			if instructions := root.Get("instructions"); instructions.Exists() {
				messages = append(messages, Message{Role: "system", Blocks: []Block{{Kind: "environment", Text: instructions.String()}}})
			}
			return append(messages, Message{Role: "user", Blocks: []Block{{Kind: "text", Text: source.String()}}}), nil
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
	if apiType == "messages" && root.Get("system").Exists() {
		messages = append(messages, Message{Role: "system", Blocks: []Block{{Kind: "environment", Text: root.Get("system").String()}}})
	}
	if apiType == "responses" && root.Get("instructions").Exists() {
		messages = append(messages, Message{Role: "system", Blocks: []Block{{Kind: "environment", Text: root.Get("instructions").String()}}})
	}
	if apiType == "gemini" && root.Get("systemInstruction").Exists() {
		messages = append(messages, Message{Role: "system", Blocks: []Block{{Kind: "environment", Text: root.Get("systemInstruction").String()}}})
	}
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
			return Message{Role: "assistant", Blocks: []Block{{Kind: "tool_call", Name: name, CallID: raw.Get("call_id").String(), Text: firstJSON(raw, "arguments", "input", "action")}}}, nil
		case "reasoning":
			return Message{}, nil
		}
		if strings.HasSuffix(kind, "_output") {
			return Message{Role: "tool", Blocks: []Block{{Kind: "tool_result", Text: toolResultText(apiType, raw.Get("output")), CallID: raw.Get("call_id").String()}}}, nil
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
	if role == "tool" {
		return Message{Role: "tool", Blocks: []Block{{Kind: "tool_result", Text: toolResultText(apiType, raw.Get("content")), CallID: raw.Get("tool_call_id").String()}}}, nil
	}
	if role != "user" && role != "assistant" && role != "system" && role != "developer" {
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
			message.Blocks = append(message.Blocks, Block{Kind: "tool_call", Name: call.Get("function.name").String(), Text: call.Get("function.arguments").String(), CallID: call.Get("id").String()})
		}
	}
	return message, nil
}

func toolResultText(apiType string, content gjson.Result) string {
	if !content.IsArray() {
		return content.String()
	}
	texts := []string{}
	for _, part := range content.Array() {
		block := normalizeBlock(apiType, part)
		if block.Kind == "image" {
			texts = append(texts, "[图片内容未提供给分析模型]")
		} else if block.Kind != "thinking" && block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func firstJSON(root gjson.Result, paths ...string) string {
	for _, path := range paths {
		if value := root.Get(path); value.Exists() {
			return value.String()
		}
	}
	return ""
}

func normalizeBlock(apiType string, part gjson.Result) Block {
	if apiType == "gemini" {
		switch {
		case part.Get("thought").Bool():
			return Block{Kind: "thinking"}
		case part.Get("functionCall").Exists():
			return Block{Kind: "tool_call", Name: part.Get("functionCall.name").String(), Text: part.Get("functionCall.args").String(), CallID: part.Get("functionCall.id").String()}
		case part.Get("functionResponse").Exists():
			return Block{Kind: "tool_result", Name: part.Get("functionResponse.name").String(), Text: part.Get("functionResponse.response").String(), CallID: part.Get("functionResponse.id").String()}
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
		return Block{Kind: "tool_call", Name: part.Get("name").String(), Text: part.Get("input").String(), CallID: part.Get("id").String()}
	case "tool_result":
		return Block{Kind: "tool_result", Text: toolResultText(apiType, part.Get("content")), CallID: part.Get("tool_use_id").String(), Error: part.Get("is_error").Bool()}
	case "thinking", "redacted_thinking":
		return Block{Kind: "thinking"}
	default:
		return Block{}
	}
}
