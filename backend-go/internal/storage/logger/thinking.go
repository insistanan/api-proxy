// 详情分析：思考摘要与工具调用关联。

package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/sqlitedb"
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

const maxToolObservations = 128

type ToolObservation struct {
	CallID    string `json:"callId"`
	Role      string `json:"role"`
	Name      string `json:"name,omitempty"`
	Source    string `json:"source"`
	Path      string `json:"path"`
	RequestID string `json:"requestId"`
	AttemptID string `json:"attemptId,omitempty"`
	IsError   bool   `json:"isError,omitempty"`
}

type ToolLinks struct {
	Observations []ToolObservation `json:"observations"`
	Limited      bool              `json:"limited"`
	Notice       string            `json:"notice"`
}

// 工具关联只接受明确的调用 ID，不用工具名、时间间隔或相同参数猜测执行关系。
func extractToolObservations(entry TrafficLog) []ToolObservation {
	source := ""
	switch entry.Phase {
	case PhaseClientRequest, PhaseClientInput:
		source = "input_history"
	case PhaseStreamSynth, PhaseUpstreamResponse:
		source = "model_output"
	default:
		return nil
	}
	if entry.Truncated || len(entry.Body) > logbody.MaxBodyBytes || !gjson.Valid(entry.Body) {
		return nil
	}
	root := gjson.Parse(entry.Body)
	observations := make([]ToolObservation, 0)
	add := func(value gjson.Result, role, path string) {
		id := value.Get("call_id").Str
		if id == "" {
			id = value.Get("tool_use_id").Str
		}
		if id == "" {
			id = value.Get("tool_call_id").Str
		}
		// Gemini functionResponse 的 id 明确对应 functionCall.id；其他结果不借用对象 id。
		// Responses 的对象 id 与 call_id 不是同一个标识，不能混用。
		usesObjectID := value.Get("type").Str == "tool_use" || strings.Contains(path, ".tool_calls.") || strings.HasSuffix(path, ".functionCall") || strings.HasSuffix(path, ".functionResponse")
		if id == "" && usesObjectID {
			id = value.Get("id").Str
		}
		if id == "" || len(id) > 512 || len(observations) >= maxToolObservations {
			return
		}
		name := value.Get("name").String()
		if name == "" {
			name = value.Get("function.name").String()
		}
		observations = append(observations, ToolObservation{
			CallID: strings.Clone(id), Role: role, Name: strings.Clone(LogPreview(name, 100)), Source: source, Path: strings.TrimPrefix(path, "."),
			RequestID: entry.RequestID, AttemptID: entry.AttemptID, IsError: value.Get("is_error").Bool(),
		})
	}
	message := func(value gjson.Result, path string) {
		switch value.Get("type").String() {
		case "function_call", "custom_tool_call", "local_shell_call", "tool_use":
			add(value, "call", path)
		case "function_call_output", "custom_tool_call_output", "tool_result":
			add(value, "result", path)
		}
		if value.Get("role").String() == "tool" {
			add(value, "result", path)
		}
		value.Get("tool_calls").ForEach(func(key, call gjson.Result) bool {
			add(call, "call", fmt.Sprintf("%s.tool_calls.%d", path, key.Int()))
			return len(observations) < maxToolObservations
		})
		for _, field := range []string{"content", "parts"} {
			value.Get(field).ForEach(func(key, block gjson.Result) bool {
				blockPath := fmt.Sprintf("%s.%s.%d", path, field, key.Int())
				switch block.Get("type").String() {
				case "tool_use":
					add(block, "call", blockPath)
				case "tool_result":
					add(block, "result", blockPath)
				}
				if call := block.Get("functionCall"); call.Exists() {
					add(call, "call", blockPath+".functionCall")
				}
				if result := block.Get("functionResponse"); result.Exists() {
					add(result, "result", blockPath+".functionResponse")
				}
				return len(observations) < maxToolObservations
			})
		}
	}
	for _, field := range []string{"messages", "input", "contents", "output"} {
		root.Get(field).ForEach(func(key, value gjson.Result) bool {
			message(value, fmt.Sprintf("%s.%d", field, key.Int()))
			return len(observations) < maxToolObservations
		})
	}
	root.Get("choices").ForEach(func(key, choice gjson.Result) bool {
		message(choice.Get("message"), fmt.Sprintf("choices.%d.message", key.Int()))
		return len(observations) < maxToolObservations
	})
	root.Get("candidates").ForEach(func(key, candidate gjson.Result) bool {
		message(candidate.Get("content"), fmt.Sprintf("candidates.%d.content", key.Int()))
		return len(observations) < maxToolObservations
	})
	message(root, "")
	return observations
}

func (s *Store) toolLinks(ctx context.Context, summary SystemLogSummary) (*ToolLinks, error) {
	if !s.toolIndex {
		return nil, nil
	}
	// 正文和工具索引有独立保留期，不能再依赖正文提取关联入口。
	seedRows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT call_id FROM log_tool_observations
		WHERE request_id = ? ORDER BY call_id LIMIT ?`, summary.RequestID, maxToolObservations+1)
	if err != nil {
		return nil, fmt.Errorf("查询工具关联入口失败: %w", err)
	}
	ids, err := sqlitedb.CollectColumn(seedRows, make([]string, 0, maxToolObservations+1))
	if err != nil {
		return nil, fmt.Errorf("读取工具关联入口失败: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// 单条正文提取也有上限；达到边界时保守提示关联可能不完整。
	limited := len(ids) >= maxToolObservations
	ids = ids[:min(len(ids), maxToolObservations)]
	args := []any{logGroupKey(summary)}
	marks := make([]string, 0, len(ids))
	for _, id := range ids {
		marks = append(marks, "?")
		args = append(args, id)
	}
	query := `SELECT o.payload_json FROM log_tool_observations o
		JOIN log_request_index i ON i.request_id = o.request_id
		WHERE i.group_key = ? AND o.call_id IN (` + strings.Join(marks, ",") + `)
		ORDER BY i.started_at, o.traffic_id, o.ordinal LIMIT 513`
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询工具关联失败: %w", err)
	}
	defer rows.Close()
	result := &ToolLinks{Observations: []ToolObservation{}, Limited: limited,
		Notice: "按明确调用 ID 关联仍在保留期内的索引；正文过期后仍可查看关联。模型输出表示提出调用，输入历史表示客户端带回的内容；不代表工具实际执行过程，不推算执行耗时，未观测到结果不代表失败"}
	seen := make(map[string]bool)
	count := 0
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		count++
		if count > 512 {
			result.Limited = true
			break
		}
		var observation ToolObservation
		if err := json.Unmarshal([]byte(body), &observation); err != nil {
			return nil, fmt.Errorf("解析工具关联失败: %w", err)
		}
		key := observation.CallID + "\x00" + observation.Role + "\x00" + observation.Source + "\x00" + observation.RequestID + "\x00" + observation.AttemptID
		if !seen[key] {
			result.Observations = append(result.Observations, observation)
			seen[key] = true
		}
	}
	return result, rows.Err()
}
