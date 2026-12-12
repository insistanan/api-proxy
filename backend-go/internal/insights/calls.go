package insights

import (
	"context"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"strings"
	"time"
)

// TextRequest.ReasoningEffort 为空时由装配层使用 high，与对话分析和群聊任务保持一致。
type TextRequest struct {
	Routing                                                          MemberRouting
	Model, System, Input, APIType, SessionKey, ReasoningEffort, Kind string
	TimeoutSecs, MaxTokens                                           int
}

type TextResult struct {
	Text, Model, ChannelName string
}

type TextCaller func(context.Context, TextRequest) (TextResult, error)
type ImageCaller func(context.Context, string) (ImageResult, error)

// ModelSelection 保留模型的入口池，不能从模型名称或上游 ServiceType 猜测入口协议。
type ModelSelection struct{ Model, Kind string }
type ModelSelector func(context.Context) (ModelSelection, error)

type ImageResult struct {
	Data []byte
	MIME string
}

var textKinds = map[string]struct{}{"messages": {}, "responses": {}, "chat": {}, "gemini": {}}

var ErrTextProtocolUnavailable = errors.New("没有可用的模型来源入口协议")

func textKind(kind string) bool { _, ok := textKinds[kind]; return ok }

// TextKind 优先沿用会话入口；无会话的成员任务按实际模型的历史主要入口选池。
// 只记录本机历史时没有可靠的入口信息，不能按客户端名或模型家族猜测。
func (s *Store) TextKind(ctx context.Context, request TextRequest, fallback string, now time.Time) (string, error) {
	if request.Kind != "" {
		if !textKind(request.Kind) {
			return "", fmt.Errorf("文字调用入口协议无效: %q", request.Kind)
		}
		return request.Kind, nil
	}
	if request.SessionKey != "" {
		var kind string
		if err := s.db.QueryRowContext(ctx, `SELECT api_type FROM sessions WHERE session_key=?`, request.SessionKey).Scan(&kind); err != nil {
			return "", fmt.Errorf("读取会话入口协议失败: %w", err)
		}
		if textKind(kind) {
			return kind, nil
		}
		return fallbackTextKind(request.Model, fallback)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT m.kind,sum(m.success) FROM session_models m JOIN sessions s USING(session_key)
		WHERE s.subagent=0 AND s.last_at>=? AND m.resolved_model=? AND m.kind IN ('messages','responses','chat','gemini')
		GROUP BY m.kind HAVING sum(m.success)>0 ORDER BY sum(m.success) DESC,m.kind LIMIT 2`, now.AddDate(0, 0, -30).UnixMilli(), request.Model)
	if err != nil {
		return "", fmt.Errorf("读取模型历史入口失败: %w", err)
	}
	type candidate struct {
		kind   string
		weight int
	}
	candidates, err := sqlitedb.CollectRows(rows, []candidate{}, func(row sqlitedb.Scanner, item *candidate) error {
		return row.Scan(&item.kind, &item.weight)
	})
	if err != nil {
		return "", err
	}
	if len(candidates) > 0 && (len(candidates) == 1 || candidates[0].weight > candidates[1].weight) {
		return candidates[0].kind, nil
	}
	return fallbackTextKind(request.Model, fallback)
}

func fallbackTextKind(model, fallback string) (string, error) {
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		if !textKind(fallback) {
			return "", fmt.Errorf("无来源任务入口协议无效: %q", fallback)
		}
		return fallback, nil
	}
	return "", fmt.Errorf("%w: 模型 %q 没有唯一的来源入口协议，请在复盘与群聊设置中指定无来源任务的入口协议", ErrTextProtocolUnavailable, model)
}
