package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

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
			var decision struct {
				Keep []int `json:"keep"`
			}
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
