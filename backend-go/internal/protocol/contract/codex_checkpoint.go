package contract

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Codex 本地压缩在普通 Responses 历史末尾追加这条 user 消息，继续使用编码助手的 instructions。
// 只匹配完整模板，不能凭用户提到 checkpoint 或 handoff 就把普通工作交给摘要模型。
const codexCheckpointPrompt = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.`

const codexCheckpointEvidence = "client:codex:checkpoint"

func isCodexCheckpoint(root map[string]json.RawMessage, items []map[string]json.RawMessage) bool {
	if len(items) < 2 {
		return false
	}
	last := items[len(items)-1]
	if string(last["role"]) != `"user"` {
		return false
	}
	text, ok := checkpointText(last["content"])
	if !ok || strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) != codexCheckpointPrompt {
		return false
	}
	for _, field := range []string{"previous_response_id", "conversation", "context_management", "compaction"} {
		if raw := root[field]; len(raw) > 0 && string(raw) != "null" {
			return false
		}
	}
	if raw := root["instructions"]; len(raw) != 0 && string(raw) != "null" && raw[0] != '"' {
		return false
	}
	var tools []json.RawMessage
	if raw := root["tools"]; len(raw) > 0 && (json.Unmarshal(raw, &tools) != nil || len(tools) != 0) {
		return false
	}
	if !slices.Contains([]string{"", "null", `"auto"`, `"none"`}, string(root["tool_choice"])) {
		return false
	}
	pending := make(map[string]string)
	for _, item := range items {
		if status := string(item["status"]); status != "" && status != "null" && status != `"completed"` {
			return false
		}
		switch string(item["type"]) {
		case "", `"message"`:
			if !checkpointFields(item, "role", "content", "phase") ||
				!slices.Contains([]string{`"system"`, `"developer"`, `"user"`, `"assistant"`}, string(item["role"])) {
				return false
			}
			if _, ok := checkpointText(item["content"]); !ok {
				return false
			}
		case `"reasoning"`:
			// 可见的推理文本可作为资料；encrypted_content 或签名由字段检查排除。
			if !checkpointFields(item, "summary", "content") {
				return false
			}
			for _, field := range []string{"summary", "content"} {
				if raw := item[field]; len(raw) != 0 && string(raw) != "null" && string(raw) != "[]" {
					if _, ok := checkpointParts(raw, `"summary_text"`, `"reasoning_text"`); !ok {
						return false
					}
				}
			}
		case `"function_call"`, `"custom_tool_call"`:
			var id, name, args string
			argField := "arguments"
			outputType := `"function_call_output"`
			if string(item["type"]) == `"custom_tool_call"` {
				argField, outputType = "input", `"custom_tool_call_output"`
			}
			if !checkpointFields(item, "call_id", "name", "namespace", argField) ||
				json.Unmarshal(item["call_id"], &id) != nil || id == "" || pending[id] != "" ||
				json.Unmarshal(item["name"], &name) != nil || name == "" ||
				len(item[argField]) == 0 || item[argField][0] != '"' || json.Unmarshal(item[argField], &args) != nil {
				return false
			}
			pending[id] = outputType
		case `"function_call_output"`, `"custom_tool_call_output"`:
			var id string
			if !checkpointFields(item, "call_id", "output") || json.Unmarshal(item["call_id"], &id) != nil ||
				pending[id] != string(item["type"]) {
				return false
			}
			if _, ok := checkpointText(item["output"]); !ok {
				return false
			}
			delete(pending, id)
		default:
			// 图片、签名推理、原生工具和引用不能作为可移植文本处理。
			return false
		}
	}
	return len(pending) == 0
}

func checkpointFields(item map[string]json.RawMessage, allowed ...string) bool {
	for key, raw := range item {
		if key != "type" && key != "id" && key != "status" && string(raw) != "null" && !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func checkpointText(raw json.RawMessage) (string, bool) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		err := json.Unmarshal(raw, &text)
		return text, err == nil
	}
	return checkpointParts(raw, `"input_text"`, `"output_text"`)
}

func checkpointParts(raw json.RawMessage, types ...string) (string, bool) {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, part := range parts {
		if !slices.Contains(types, string(part["type"])) {
			return "", false
		}
		var text string
		if !checkpointFields(part, "text", "annotations") ||
			(len(part["annotations"]) > 0 && string(part["annotations"]) != "[]") ||
			len(part["text"]) == 0 || part["text"][0] != '"' || json.Unmarshal(part["text"], &text) != nil {
			return "", false
		}
		b.WriteString(text)
	}
	return b.String(), true
}

// SummaryPoolBody 在确认委托后，从已经过安全检查的正文生成独立文本；历史工具只作为资料。
func (r CompactionRequest) SummaryPoolBody(body []byte) ([]byte, error) {
	if r.Evidence != codexCheckpointEvidence {
		return body, nil
	}
	var root map[string]json.RawMessage
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(root["input"], &items); err != nil {
		return nil, err
	}
	if !isCodexCheckpoint(root, items) {
		return nil, fmt.Errorf("处理后的 Codex 历史不再符合独立文本摘要条件")
	}
	history, err := json.Marshal(struct {
		Instructions json.RawMessage              `json:"instructions,omitempty"`
		Messages     []map[string]json.RawMessage `json:"messages"`
	}{root["instructions"], items[:len(items)-1]})
	if err != nil {
		return nil, err
	}
	request := map[string]any{"instructions": codexCheckpointPrompt, "input": string(history)}
	for _, key := range []string{"model", "stream", "stream_options", "max_output_tokens"} {
		if raw := root[key]; len(raw) > 0 {
			request[key] = raw
		}
	}
	return json.Marshal(request)
}
