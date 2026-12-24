package history

import (
	"context"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

func injected(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{"# AGENTS.md instructions", "<environment_context>", "<system-reminder>", "<permissions instructions>"} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func messageText(message Message) string {
	var texts []string
	for _, block := range message.Blocks {
		if block.Kind == "text" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func readMessages(ctx context.Context, item Session) ([]Message, []string, error) {
	return readMessagesWithLimit(ctx, item, 512<<20)
}

func readMessagesWithLimit(ctx context.Context, item Session, inputLimit int64) ([]Message, []string, error) {
	if item.Agent != "pi" {
		return readLinearMessages(ctx, item, inputLimit)
	}
	var records []gjson.Result
	err := readJSONL(ctx, item.Source, maxSourceBytes, true, func(record gjson.Result) error {
		records = append(records, record)
		if len(records) > 200000 {
			return fmt.Errorf("会话记录超过 200000 条，请缩小会话")
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	notices := []string{}
	latest := map[string]int{}
	leaf := ""
	for index, record := range records {
		id := record.Get("id").String()
		if id == "" || record.Get("type").String() == "session" {
			continue
		}
		latest[id] = index
		leaf = id
	}
	active := make([]bool, len(records))
	for leaf != "" {
		index, exists := latest[leaf]
		if !exists {
			notices = append(notices, "活动分支缺少父记录，仅展示可解析部分")
			break
		}
		if active[index] {
			notices = append(notices, "会话分支存在循环，仅展示可解析部分")
			break
		}
		active[index] = true
		leaf = records[index].Get("parentId").String()
	}
	collector := newMessageCollector(item.Agent, 0)
	for index, record := range records {
		if active[index] {
			// pi 已限制输入总量；只有线性历史额外限制保留正文。
			if err := collector.add(record); err != nil {
				return nil, nil, err
			}
		}
	}
	return collector.messages, notices, nil
}

// 线性历史逐行解析后即释放原始 JSON，避免原始记录、图片和解析结果同时驻留。
// 输入总量与保留正文分别限额；大文件中的加密思考不会挤占可读会话预算。
func readLinearMessages(ctx context.Context, item Session, inputLimit int64) ([]Message, []string, error) {
	collector := newMessageCollector(item.Agent, maxSourceBytes)
	records := 0
	err := readJSONL(ctx, item.Source, inputLimit, true, func(record gjson.Result) error {
		records++
		if records > 200000 {
			return fmt.Errorf("会话记录超过 200000 条，请在原生客户端处理")
		}
		return collector.add(record)
	})
	return collector.messages, nil, err
}

type messageCollector struct {
	agent, model string
	messages     []Message
	seen         map[string]bool
	size, limit  int
}

func newMessageCollector(agent string, limit int) messageCollector {
	return messageCollector{agent: agent, messages: []Message{}, seen: map[string]bool{}, limit: limit}
}

func (c *messageCollector) add(record gjson.Result) error {
	switch record.Get("type").String() {
	case "turn_context":
		if c.agent == "codex" {
			c.model = record.Get("payload.model").String()
		}
	case "model_change":
		if c.agent == "pi" {
			c.model = record.Get("modelId").String()
		}
	}
	for _, message := range parseRecord(c.agent, record) {
		if len(message.Blocks) == 0 || (message.ID != "" && c.seen[message.ID]) {
			continue
		}
		if message.Role == "assistant" && message.Model == "" {
			message.Model = c.model
		}
		if message.ID == "" {
			message.ID = fmt.Sprintf("message-%d", len(c.messages))
		}
		if c.limit > 0 {
			c.size += 256 + len(message.ID) + len(message.Model)
			for _, block := range message.Blocks {
				c.size += 128 + len(block.Text) + len(block.Name) + len(block.CallID)
			}
			if c.size > c.limit {
				return ErrSessionTooLarge
			}
		}
		c.seen[message.ID] = true
		c.messages = append(c.messages, message)
	}
	return nil
}

func parseRecord(agent string, record gjson.Result) []Message {
	kind := record.Get("type").String()
	message := record
	role := record.Get("role").String()
	switch agent {
	case "claude":
		if kind != "user" && kind != "assistant" {
			return nil
		}
		message = record.Get("message")
		role = kind
	case "codex":
		if kind != "response_item" {
			return nil
		}
		message = record.Get("payload")
		role = message.Get("role").String()
		payloadType := message.Get("type").String()
		switch payloadType {
		case "function_call", "custom_tool_call":
			blockKind := "tool_call"
			if strings.Contains(strings.ToLower(message.Get("name").String()), "patch") {
				blockKind = "diff"
			}
			return []Message{{ID: first(message, "id", "call_id"), Role: "assistant", Time: timestamp(record.Get("timestamp")), Blocks: []Block{{Kind: blockKind, Name: message.Get("name").String(), CallID: message.Get("call_id").String(), Text: first(message, "arguments", "input")}}}}
		case "function_call_output", "custom_tool_call_output":
			return []Message{{Role: "tool", Time: timestamp(record.Get("timestamp")), Blocks: []Block{{Kind: "tool_result", CallID: message.Get("call_id").String(), Text: toolOutputText(message.Get("output"))}}}}
		case "reasoning":
			text := []string{}
			for _, part := range message.Get("summary").Array() {
				if part.Get("text").Exists() {
					text = append(text, part.Get("text").String())
				}
			}
			if len(text) == 0 {
				text = append(text, "此思考记录仅包含加密内容或签名，正文不可见")
			}
			return []Message{{ID: message.Get("id").String(), Role: "assistant", Time: timestamp(record.Get("timestamp")), Blocks: []Block{{Kind: "thinking", Text: strings.Join(text, "\n")}}}}
		case "message":
		default:
			return nil
		}
	case "pi":
		if kind != "message" {
			return nil
		}
		message = record.Get("message")
		role = message.Get("role").String()
	case "dsh":
		if operation := record.Get("surfaceOp"); operation.Get("op").String() == "replace" || operation.String() == "replace" {
			return nil
		}
		switch kind {
		case "user/message":
			role = "user"
			message = record.Get("data")
		case "assistant/message":
			role = "assistant"
			message = record.Get("data.message")
		case "tool/result":
			role = "tool"
			message = record.Get("data.message")
		default:
			return nil
		}
	}
	if role == "" {
		return nil
	}
	if role == "toolResult" {
		role = "tool"
	}
	if role == "developer" {
		role = "system"
	}
	result := Message{ID: first(message, "id", "uuid"), Role: role, Time: timestamp(record.Get("timestamp")), Model: first(message, "model", "source.model"), Blocks: []Block{}}
	if agent == "claude" {
		if uuid := record.Get("uuid").String(); uuid != "" {
			result.ID = uuid
		}
	}
	if result.ID == "" {
		result.ID = first(record, "uuid", "id")
	}
	if result.Time == 0 {
		result.Time = timestamp(message.Get("timestamp"))
	}
	if result.Time == 0 {
		result.Time = timestamp(record.Get("time"))
	}
	result.Blocks = contentBlocks(message.Get("content"))
	if role == "tool" {
		result.Blocks = []Block{{Kind: "tool_result", Text: contentText(message.Get("content")), Name: message.Get("toolName").String(), CallID: first(message, "toolCallId", "tool_use_id"), Error: message.Get("isError").Bool()}}
	}
	usage := message.Get("usage")
	if agent == "dsh" {
		usage = record.Get("data.usage")
	}
	if usage.IsObject() {
		result.Usage = map[string]float64{}
		for label, paths := range map[string][]string{
			"input": {"input_tokens", "inputTokens", "input"}, "output": {"output_tokens", "outputTokens", "output"},
			"cacheRead": {"cache_read_input_tokens", "cacheReadTokens", "cacheRead"}, "cacheWrite": {"cache_creation_input_tokens", "cacheWriteTokens", "cacheWrite"}, "cost": {"cost.total"},
		} {
			for _, path := range paths {
				if value := usage.Get(path); value.Type == gjson.Number {
					result.Usage[label] = value.Float()
					break
				}
			}
		}
	}
	if result.Role == "user" {
		return splitUserToolResults(result)
	}
	return []Message{result}
}

// Claude 将工具结果和下一轮用户输入一起写入 user 记录，结果应归到前一轮。
func splitUserToolResults(message Message) []Message {
	count := 0
	for _, block := range message.Blocks {
		if block.Kind == "tool_result" {
			count++
		}
	}
	if count == 0 {
		return []Message{message}
	}
	if count == len(message.Blocks) {
		message.Role = "tool"
		return []Message{message}
	}

	tool := Message{Role: "tool", Time: message.Time, Model: message.Model, Blocks: make([]Block, 0, count)}
	// 无 ID 时保留空值，由收集器分别编号，避免所有匿名工具结果共用一个 ID。
	if message.ID != "" {
		tool.ID = message.ID + "#tool"
	}
	blocks := message.Blocks
	message.Blocks = make([]Block, 0, len(blocks)-count)
	for _, block := range blocks {
		if block.Kind == "tool_result" {
			tool.Blocks = append(tool.Blocks, block)
		} else {
			message.Blocks = append(message.Blocks, block)
		}
	}
	return []Message{tool, message}
}

func toolOutputText(content gjson.Result) string {
	if content.IsArray() {
		return contentText(content)
	}
	return content.String()
}

func contentText(content gjson.Result) string {
	if content.Type == gjson.String {
		return content.String()
	}
	texts := []string{}
	for _, block := range contentBlocks(content) {
		if block.Kind == "thinking" {
			continue
		}
		if block.Kind == "image" {
			texts = append(texts, "[图片内容未提供给分析模型]")
			continue
		}
		if block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func contentBlocks(content gjson.Result) []Block {
	if content.Type == gjson.String {
		return []Block{{Kind: "text", Text: content.String()}}
	}
	blocks := []Block{}
	for _, part := range content.Array() {
		kind := part.Get("type").String()
		block := Block{Kind: "text"}
		switch kind {
		case "text", "input_text", "output_text", "summary_text":
			block.Text = part.Get("text").String()
		case "thinking", "reasoning":
			block.Kind = "thinking"
			block.Text = first(part, "thinking", "text")
		case "redacted_thinking":
			block.Kind = "thinking"
			block.Text = "此思考记录仅包含加密内容或签名，正文不可见"
		case "tool_use", "toolCall", "tool-call":
			block.Kind = "tool_call"
			block.Name = part.Get("name").String()
			block.CallID = part.Get("id").String()
			block.Text = first(part, "input", "arguments")
			if strings.Contains(strings.ToLower(block.Name), "patch") {
				block.Kind = "diff"
			}
		case "tool_result":
			block.Kind = "tool_result"
			block.CallID = part.Get("tool_use_id").String()
			block.Error = part.Get("is_error").Bool()
			block.Text = contentText(part.Get("content"))
		case "image":
			block.Kind = "image"
			block.MediaType = first(part, "source.media_type", "mimeType")
			if encoded := first(part, "source.data", "data"); encoded != "" {
				block.Text = "data:" + block.MediaType + ";base64," + encoded
			} else {
				block.Text = first(part, "source.url", "url")
			}
		case "input_image", "image_url":
			block.Kind = "image"
			block.Text = first(part, "image_url.url", "image_url", "url")
		default:
			block.Kind = "notice"
			block.Text = "暂未支持的内容块: " + kind
		}
		if block.Text != "" || block.Kind == "image" || block.Kind == "tool_result" {
			blocks = append(blocks, block)
		}
	}
	return blocks
}
