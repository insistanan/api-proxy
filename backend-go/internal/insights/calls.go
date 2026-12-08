package insights

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// TextRequest.ReasoningEffort 为空时不覆盖渠道思考档位；短输出任务不能沿用长分析的高档位，
// 否则思考会挤占输出上限。
type TextRequest struct {
	Model, System, Input, APIType, SessionKey, ReasoningEffort string
	TimeoutSecs, MaxTokens                                     int
}

type TextResult struct {
	Text, Model, ChannelName string
}

type TextCaller func(context.Context, TextRequest) (TextResult, error)
type ImageCaller func(context.Context, string) (ImageResult, error)
type ModelSelector func(context.Context) (string, error)

type ImageResult struct {
	Data []byte
	MIME string
}

type HistoricalRoute struct{ Kind, ChannelID, RequestedModel string }

func (s *Store) HistoricalRoute(ctx context.Context, model string, now time.Time) (HistoricalRoute, error) {
	var route HistoricalRoute
	err := s.db.QueryRowContext(ctx, `SELECT m.kind, m.channel_id FROM session_models m JOIN sessions s USING(session_key)
		WHERE s.subagent=0 AND s.last_at>=? AND m.resolved_model=? GROUP BY m.kind, m.channel_id
		HAVING sum(m.success)>0 ORDER BY sum(m.success) DESC, m.kind, m.channel_id LIMIT 1`, now.AddDate(0, 0, -30).UnixMilli(), model).
		Scan(&route.Kind, &route.ChannelID)
	if err == sql.ErrNoRows {
		return route, nil
	}
	if err != nil {
		return route, fmt.Errorf("读取模型历史渠道失败: %w", err)
	}
	err = s.db.QueryRowContext(ctx, `SELECT m.requested_model FROM session_models m JOIN sessions s USING(session_key)
		WHERE s.subagent=0 AND s.last_at>=? AND m.resolved_model=? AND m.requested_model<>'' GROUP BY m.requested_model
		ORDER BY sum(m.success+m.failure) DESC, m.requested_model LIMIT 1`, now.AddDate(0, 0, -30).UnixMilli(), model).Scan(&route.RequestedModel)
	if err == sql.ErrNoRows {
		route.RequestedModel = model
		return route, nil
	}
	if err != nil {
		return route, fmt.Errorf("读取模型历史映射名失败: %w", err)
	}
	return route, nil
}
