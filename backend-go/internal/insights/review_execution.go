package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

type promptTurn struct {
	Number        int            `json:"number"`
	UserText      string         `json:"userText"`
	AssistantText string         `json:"assistantText"`
	ToolNames     []string       `json:"toolNames"`
	Context       []ContextEvent `json:"context,omitempty"`
	OmittedEvents int            `json:"omittedEvents,omitempty"`
}

func promptTurns(turns []Turn) []promptTurn {
	result := make([]promptTurn, len(turns))
	for i, turn := range turns {
		result[i] = promptTurn{turn.Number, turn.UserText, turn.AssistantText, turn.ToolNames, turn.Context, turn.OmittedEvents}
	}
	return result
}

// redactTurns 返回模型实际可见的脱敏轮次，原文校验必须基于它而不是数据库原文。
func (s *Service) redactTurns(turns []Turn) []Turn {
	result := make([]Turn, len(turns))
	for i, turn := range turns {
		turn.UserText = s.redact(turn.UserText)
		turn.AssistantText = s.redact(turn.AssistantText)
		turn.ToolNames = append([]string{}, turn.ToolNames...)
		for j := range turn.ToolNames {
			turn.ToolNames[j] = s.redact(turn.ToolNames[j])
		}
		turn.Context = append([]ContextEvent{}, turn.Context...)
		for j := range turn.Context {
			turn.Context[j].Text = s.redact(turn.Context[j].Text)
			turn.Context[j].Name = s.redact(turn.Context[j].Name)
			turn.Context[j].CallID = s.redact(turn.Context[j].CallID)
			turn.Context[j].Model = s.redact(turn.Context[j].Model)
		}
		result[i] = turn
	}
	return result
}

func batchTurns(turns []Turn) ([][]Turn, error) {
	return batchByBudget(turns, 23000, func(turn Turn) (int, error) {
		// 计入 JSON 转义和模型、调用 ID 等全部字段，另留前情与外层结构预算。
		encoded, err := json.Marshal(promptTurns([]Turn{turn})[0])
		if err != nil {
			return 0, err
		}
		cost := tokenusage.EstimateTokens(string(encoded)) + 1
		if cost > 23000 {
			return 0, fmt.Errorf("第 %d 轮超过分析输入上限，无法在单轮预算内分析", turn.Number)
		}
		return cost, nil
	})
}

type reviewOverview struct {
	Overall   string   `json:"overall"`
	Strengths []string `json:"strengths"`
}

func (s *Service) mergeReviews(ctx context.Context, task ReviewTask, contents []ReviewContent) (ReviewContent, TextResult, error) {
	system, err := promptText("review_merge")
	if err != nil {
		return ReviewContent{}, TextResult{}, err
	}
	level := make([]reviewOverview, len(contents))
	for i, content := range contents {
		level[i] = reviewOverview{content.Overall, content.Strengths}
	}
	var output TextResult
	for len(level) > 1 {
		groups, err := batchByBudget(level, 24000, func(overview reviewOverview) (int, error) {
			data, err := json.Marshal(overview)
			if err != nil {
				return 0, err
			}
			n := tokenusage.EstimateTokens(string(data))
			if n > 24000 {
				return 0, fmt.Errorf("单批复盘概述超过汇总输入上限")
			}
			return n, nil
		})
		if err != nil {
			return ReviewContent{}, output, err
		}
		if len(groups) >= len(level) {
			return ReviewContent{}, output, fmt.Errorf("复盘概述过长，无法在汇总预算内合并")
		}
		if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET total=total+?,updated_at=? WHERE task_id=? AND status='running'`, len(groups), time.Now().UnixMilli(), task.ID); err != nil {
			return ReviewContent{}, output, err
		}
		next := make([]reviewOverview, 0, len(groups))
		for _, group := range groups {
			var merged reviewOverview
			output, err = s.callJSON(ctx, TextRequest{Model: task.Model, System: system, APIType: "insights_review", SessionKey: task.SessionKey, ReasoningEffort: "high", TimeoutSecs: 300, MaxTokens: 4096}, group, &merged)
			if err != nil {
				return ReviewContent{}, output, err
			}
			if err := validateReview(ReviewContent{Overall: merged.Overall, Strengths: merged.Strengths, Items: []ReviewItem{}}, nil); err != nil {
				return ReviewContent{}, output, err
			}
			next = append(next, merged)
			if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET done=done+1,updated_at=? WHERE task_id=? AND status='running'`, time.Now().UnixMilli(), task.ID); err != nil {
				return ReviewContent{}, output, err
			}
		}
		level = next
	}
	return ReviewContent{Overall: level[0].Overall, Strengths: level[0].Strengths}, output, nil
}

func (s *Service) executeReview(ctx context.Context, task ReviewTask) error {
	detail, err := s.store.Session(ctx, task.SessionKey, false)
	if err != nil {
		return err
	}
	turns := s.redactTurns(detail.Turns)
	batches, err := batchTurns(turns)
	if err != nil {
		return err
	}
	if len(batches) == 0 {
		return fmt.Errorf("会话没有可分析的轮次")
	}
	total := len(batches)
	if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET total=?,updated_at=? WHERE task_id=? AND status='running'`, total, time.Now().UnixMilli(), task.ID); err != nil {
		return err
	}
	system, err := promptText("review")
	if err != nil {
		return err
	}
	note := ""
	contents := []ReviewContent{}
	items := []ReviewItem{}
	var output TextResult
	for i, batch := range batches {
		input := struct {
			ContextNote string       `json:"context_note"`
			Turns       []promptTurn `json:"turns"`
		}{note, promptTurns(batch)}
		var parsed reviewBatchOutput
		output, err = s.callJSON(ctx, TextRequest{Model: task.Model, System: system, APIType: "insights_review", SessionKey: task.SessionKey, ReasoningEffort: "high", TimeoutSecs: 600, MaxTokens: 8192}, input, &parsed)
		if err != nil {
			return err
		}
		if err := validateReview(parsed.ReviewContent, batch); err != nil {
			return err
		}
		if i < len(batches)-1 {
			if strings.TrimSpace(parsed.ContextNote) == "" {
				return fmt.Errorf("复盘前情为空")
			}
			note = firstRunes(parsed.ContextNote, 300)
		}
		contents = append(contents, parsed.ReviewContent)
		items = append(items, parsed.Items...)
		if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET done=?,updated_at=? WHERE task_id=? AND status='running'`, i+1, time.Now().UnixMilli(), task.ID); err != nil {
			return err
		}
	}
	content := contents[0]
	if len(contents) > 1 {
		items, err = s.auditReviewItems(ctx, task, items, batches)
		if err != nil {
			return err
		}
		content, output, err = s.mergeReviews(ctx, task, contents)
		if err != nil {
			return err
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Turn < items[j].Turn })
	content.Items = items
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.store.saveReport(ctx, task, ReviewReport{SessionKey: task.SessionKey, TaskID: task.ID, Model: output.Model, ChannelName: output.ChannelName, TurnsCovered: len(turns), Content: content, CreatedAt: time.Now().UnixMilli()})
}

// auditReviewItems 用后续各批的执行证据复核既有问题。模型只能保留或删除，
// 不能修改已通过原文校验的条目，也不能凭合并摘要新增结论。
func (s *Service) auditReviewItems(ctx context.Context, task ReviewTask, items []ReviewItem, batches [][]Turn) ([]ReviewItem, error) {
	system, err := promptText("review_audit")
	if err != nil {
		return nil, err
	}
	for _, batch := range batches[1:] {
		kept := []ReviewItem{}
		for start := 0; start < len(items); {
			end, cost := start, 0
			for end < len(items) {
				data, err := json.Marshal(items[end])
				if err != nil {
					return nil, err
				}
				n := tokenusage.EstimateTokens(string(data)) + 32
				if n > 8000 {
					return nil, fmt.Errorf("单条复盘问题超过复核输入上限")
				}
				if end > start && cost+n > 8000 {
					break
				}
				cost += n
				end++
			}
			group := items[start:end]
			// 当前批及后面的条目没有更晚证据可看，无需在此调用。
			candidates := []ReviewItem{}
			for _, item := range group {
				if item.Turn < batch[0].Number {
					candidates = append(candidates, item)
				} else {
					kept = append(kept, item)
				}
			}
			start = end
			if len(candidates) == 0 {
				continue
			}
			input, err := json.Marshal(map[string]any{"candidates": candidates, "later_turns": promptTurns(batch)})
			if err != nil {
				return nil, err
			}
			if tokenusage.EstimateTokens(s.redact(string(input))) > 33000 {
				return nil, fmt.Errorf("复核内容超过分析输入上限")
			}
			if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET total=total+1,updated_at=? WHERE task_id=? AND status='running'`, time.Now().UnixMilli(), task.ID); err != nil {
				return nil, err
			}
			output, err := s.text(ctx, TextRequest{Model: task.Model, System: system, Input: s.redact(string(input)), APIType: "insights_review", SessionKey: task.SessionKey, ReasoningEffort: "high", TimeoutSecs: 600, MaxTokens: 4096})
			if err != nil {
				return nil, err
			}
			var decision reviewAuditDecision
			if err := ParseOutput(s.redact(output.Text), &decision); err != nil {
				return nil, err
			}
			if decision.Keep == nil {
				return nil, fmt.Errorf("复核缺少 keep 决策")
			}
			seen := map[int]bool{}
			for _, index := range decision.Keep {
				if index < 0 || index >= len(candidates) || seen[index] {
					return nil, fmt.Errorf("复核返回无效或重复的问题编号 %d", index)
				}
				seen[index] = true
				kept = append(kept, candidates[index])
			}
			if _, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET done=done+1,updated_at=? WHERE task_id=? AND status='running'`, time.Now().UnixMilli(), task.ID); err != nil {
				return nil, err
			}
		}
		items = kept
	}
	return items, nil
}
