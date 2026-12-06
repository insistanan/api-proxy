package insights

import (
	"context"
	"fmt"
	"time"
)

type DailyUsage struct {
	ChatCalls       int `json:"chatCalls"`
	BackgroundCalls int `json:"backgroundCalls"`
}

type Status struct {
	Extraction         ExtractionStatus `json:"extraction"`
	Cursor             ExtractCursor    `json:"cursor"`
	Sessions           int              `json:"sessions"`
	UserTurns          int              `json:"userTurns"`
	Today              DailyUsage       `json:"today"`
	RunningReviewTask  string           `json:"runningReviewTask"`
	RunningChatRound   string           `json:"runningChatRound"`
	RunningBackgrounds int              `json:"runningBackgrounds"`
}

func (s *Store) Status(ctx context.Context, now time.Time) (Status, error) {
	var status Status
	cursor, err := s.ExtractCursor(ctx)
	if err != nil {
		return status, err
	}
	status.Cursor = cursor
	err = s.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM sessions WHERE subagent=0),
		COALESCE((SELECT sum(user_turns) FROM sessions WHERE subagent=0), 0),
		COALESCE((SELECT chat_calls FROM daily_usage WHERE day=?), 0),
		COALESCE((SELECT background_calls FROM daily_usage WHERE day=?), 0),
		COALESCE((SELECT task_id FROM review_tasks WHERE status='running' ORDER BY created_at LIMIT 1), ''),
		COALESCE((SELECT round_id FROM chat_rounds WHERE status='running' ORDER BY started_at LIMIT 1), ''),
		(SELECT count(*) FROM jobs WHERE status='running')`, now.Format("2006-01-02"), now.Format("2006-01-02")).
		Scan(&status.Sessions, &status.UserTurns, &status.Today.ChatCalls, &status.Today.BackgroundCalls,
			&status.RunningReviewTask, &status.RunningChatRound, &status.RunningBackgrounds)
	if err != nil {
		return status, fmt.Errorf("读取对话素材状态失败: %w", err)
	}
	return status, nil
}
