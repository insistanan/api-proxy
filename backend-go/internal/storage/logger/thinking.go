package logger

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
)

// ThinkingSummary 仅在读取详情时计算，不保存思考正文或签名值。
type ThinkingSummary struct {
	Model           string `json:"model,omitempty"`
	Mode            string `json:"mode,omitempty"`
	Effort          string `json:"effort,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	ClearThinking   *bool  `json:"clearThinking,omitempty"`
	Budget          string `json:"budget,omitempty"`
	MaxTokens       string `json:"maxTokens,omitempty"`
	Blocks          int    `json:"blocks"`
	Characters      int    `json:"characters"`
	Signed          int    `json:"signed"`
	EmptySignature  int    `json:"emptySignature"`
	Redacted        int    `json:"redacted"`
	ToolCalls       int    `json:"toolCalls"`
	MissingHistory  bool   `json:"missingHistory,omitempty"`
	toolIDs         []string
}

func (s *ThinkingSummary) block(block gjson.Result) {
	switch block.Get("type").Str {
	case "thinking":
		s.Blocks++
		s.Characters += utf8.RuneCountInString(block.Get("thinking").Str)
		if signature := block.Get("signature"); strings.TrimSpace(signature.Str) != "" {
			s.Signed++
		} else if signature.Exists() {
			s.EmptySignature++
		}
	case "redacted_thinking":
		s.Redacted++
	case "tool_use":
		s.ToolCalls++
		if id := block.Get("id").Str; id != "" && len(id) <= 512 && len(s.toolIDs) < maxToolObservations {
			s.toolIDs = append(s.toolIDs, id)
		}
	}
}

func (s *ThinkingSummary) content(content gjson.Result) {
	if content.IsArray() {
		content.ForEach(func(_, block gjson.Result) bool {
			s.block(block)
			return true
		})
	}
}

func analyzeThinking(ctx context.Context, entry TrafficLog) *ThinkingSummary {
	if entry.Truncated || entry.Body == "" || (entry.BodyState != "" && entry.BodyState != "stored") {
		return nil
	}
	switch entry.Phase {
	case PhaseClientRequest, PhaseUpstreamRequest:
	case PhaseUpstreamResponse:
		if entry.StatusCode >= 300 {
			return nil
		}
	default:
		return nil
	}
	if !gjson.Valid(entry.Body) {
		if entry.Phase == PhaseUpstreamResponse && strings.Contains(entry.Body, "message_start") {
			return streamThinking(ctx, entry.Body)
		}
		return nil
	}
	root := gjson.Parse(entry.Body)
	s := &ThinkingSummary{Model: root.Get("model").Str}
	if entry.Phase == PhaseUpstreamResponse {
		if !root.Get("content").IsArray() {
			return nil
		}
		s.content(root.Get("content"))
		return s
	}
	messages := root.Get("messages")
	if !messages.IsArray() || (entry.Phase == PhaseUpstreamRequest && strings.Contains(entry.URL, "/chat/completions")) {
		return nil
	}
	s.Mode = root.Get("thinking.type").Str
	s.Effort = root.Get("output_config.effort").Str
	s.ReasoningEffort = root.Get("reasoning_effort").Str
	s.Budget = root.Get("thinking.budget_tokens").String()
	s.MaxTokens = root.Get("max_tokens").String()
	if clear := root.Get("thinking.clear_thinking"); clear.Type == gjson.False || clear.Type == gjson.True {
		value := clear.Bool()
		s.ClearThinking = &value
	}
	messages.ForEach(func(_, message gjson.Result) bool {
		if message.Get("role").Str == "assistant" {
			s.content(message.Get("content"))
		}
		return true
	})
	return s
}

// 同一块的签名可能分多次到达，只计算一次。
func streamThinking(ctx context.Context, body string) *ThinkingSummary {
	reader := codec.NewSSEEventReader(ctx, strings.NewReader(body))
	defer reader.Release()
	s := &ThinkingSummary{}
	var started, stopped bool
	type blockState struct{ thinking, signed, empty bool }
	active := make(map[int64]blockState)
	for reader.Scan() {
		data := reader.Event().Data
		if data == "" || data == codec.SSEDoneMarker {
			continue
		}
		if !gjson.Valid(data) {
			return nil
		}
		event := gjson.Parse(data)
		index := event.Get("index")
		switch event.Get("type").Str {
		case "message_start":
			if started {
				return nil
			}
			started = true
			s.Model = event.Get("message.model").Str
			s.content(event.Get("message.content"))
		case "content_block_start":
			block := event.Get("content_block")
			if _, exists := active[index.Int()]; exists || index.Type != gjson.Number || !block.IsObject() {
				return nil
			}
			s.block(block)
			sig := block.Get("signature")
			active[index.Int()] = blockState{block.Get("type").Str == "thinking", strings.TrimSpace(sig.Str) != "", sig.Exists()}
		case "content_block_delta":
			state, ok := active[index.Int()]
			if !ok || index.Type != gjson.Number {
				return nil
			}
			delta := event.Get("delta")
			switch delta.Get("type").Str {
			case "thinking_delta":
				if !state.thinking || delta.Get("thinking").Type != gjson.String {
					return nil
				}
				s.Characters += utf8.RuneCountInString(delta.Get("thinking").Str)
			case "signature_delta":
				if !state.thinking || state.signed {
					continue
				}
				if strings.TrimSpace(delta.Get("signature").Str) != "" {
					if state.empty {
						s.EmptySignature--
					}
					s.Signed++
					state.signed = true
				} else if !state.empty {
					s.EmptySignature++
					state.empty = true
				}
				active[index.Int()] = state
			}
		case "content_block_stop":
			if _, ok := active[index.Int()]; !ok || index.Type != gjson.Number {
				return nil
			}
			delete(active, index.Int())
		case "message_stop":
			stopped = true
		case "error":
			return nil
		}
	}
	if !started || !stopped || len(active) > 0 || reader.Err() != nil {
		return nil
	}
	return s
}

// 只检查最近的助手调用及其结果，避免把更早的同名工具误报为本轮缺失。
func continuationIDs(body string) map[string]bool {
	messages := gjson.Get(body, "messages").Array()
	if len(messages) < 2 {
		return nil
	}
	assistant, user := messages[len(messages)-2], messages[len(messages)-1]
	if assistant.Get("role").Str != "assistant" || user.Get("role").Str != "user" {
		return nil
	}
	var last ThinkingSummary
	last.content(assistant.Get("content"))
	if last.Blocks+last.Redacted > 0 || len(last.toolIDs) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(last.toolIDs))
	for _, id := range last.toolIDs {
		ids[id] = false
	}
	matched := false
	for _, result := range user.Get("content").Array() {
		if result.Get("type").Str == "tool_result" {
			id := result.Get("tool_use_id").Str
			if _, ok := ids[id]; ok {
				ids[id] = true
				matched = true
			}
		}
	}
	if !matched {
		return nil
	}
	return ids
}

func (s *Store) attachThinking(ctx context.Context, entries []TrafficLog, change *ContextChange) error {
	for i := range entries {
		entry := &entries[i]
		entry.Thinking = analyzeThinking(ctx, *entry)
		if entry.Phase != PhaseClientRequest || entry.Thinking == nil || entry.Thinking.ToolCalls == 0 || change == nil || change.PreviousRequestID == "" {
			continue
		}
		ids := continuationIDs(entry.Body)
		if len(ids) == 0 {
			continue
		}
		query := s.trafficSelect() + ` WHERE t.request_id = ? AND t.phase = 'upstream_response' ORDER BY t.id DESC LIMIT 1`
		rows, err := s.readDB.QueryContext(ctx, query, change.PreviousRequestID)
		if err != nil {
			return fmt.Errorf("查询前序思考记录失败: %w", err)
		}
		previous, err := s.collectTrafficRows(rows, true, false)
		if err != nil {
			return err
		}
		if len(previous) == 0 {
			continue
		}
		result := analyzeThinking(ctx, previous[0])
		if result != nil && result.Blocks > 0 {
			for _, id := range result.toolIDs {
				if ids[id] {
					entry.Thinking.MissingHistory = true
				}
			}
		}
	}
	return ctx.Err()
}
