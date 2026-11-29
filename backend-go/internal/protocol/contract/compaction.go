package contract

import (
	"encoding/json"
	"strings"
)

// CompactionRequest 区分原生控制、自动策略与历史重放。
type CompactionRequest struct {
	Kind     string
	Evidence string
}

func (r CompactionRequest) Native() bool {
	return r.Kind == "native" || r.Kind == "automatic" || r.Kind == "history"
}

// DetectCompaction 只检查协议位置；工具数据和用户文本中的同名字段不是控制信号。
func DetectCompaction(protocol, path string, body []byte) (CompactionRequest, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return CompactionRequest{}, err
	}
	r := CompactionRequest{}
	if protocol == "responses" && strings.HasSuffix(strings.TrimRight(path, "/"), "/responses/compact") {
		r.Kind, r.Evidence = "native", "responses/compact"
	}
	var control struct {
		Type string `json:"type"`
	}
	if protocol == "messages" && json.Unmarshal(root["compaction"], &control) == nil && control.Type == "summarize" {
		r.Kind, r.Evidence = "native", "compaction:summarize"
	}
	if r.Kind == "" && hasCompactionPolicy(root["context_management"]) {
		r.Kind, r.Evidence = "automatic", "context_management"
	}
	var items []map[string]json.RawMessage
	if protocol == "responses" {
		_ = json.Unmarshal(root["input"], &items)
	} else {
		var messages []struct {
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(root["messages"], &messages)
		for _, message := range messages {
			var blocks []map[string]json.RawMessage
			if json.Unmarshal(message.Content, &blocks) == nil {
				items = append(items, blocks...)
			}
		}
	}
	for _, item := range items {
		var typ string
		_ = json.Unmarshal(item["type"], &typ)
		if typ == "compaction_trigger" && protocol == "responses" {
			r.Kind, r.Evidence = "native", "compaction_trigger"
		}
		if r.Kind == "" && (typ == "compaction" || typ == "compaction_summary") {
			r.Kind, r.Evidence = "history", typ
		}
	}
	return r, nil
}

func hasCompactionPolicy(raw json.RawMessage) bool {
	var policies []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &policies) != nil {
		var object struct {
			Edits []struct {
				Type string `json:"type"`
			} `json:"edits"`
		}
		if json.Unmarshal(raw, &object) != nil {
			return false
		}
		policies = object.Edits
	}
	for _, policy := range policies {
		if policy.Type == "compaction" || strings.HasPrefix(policy.Type, "compact_") {
			return true
		}
	}
	return false
}
