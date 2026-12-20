package agentflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	FeedbackProgress = "progress"
	FeedbackDecision = "decision"
	FeedbackFinish   = "finish"
	FeedbackFail     = "fail"
)

// TurnFeedback 不接受客户端自行指定会话。实际归属由本机通道核验后单独传入。
type TurnFeedback struct {
	RunID    string           `json:"runId"`
	TurnID   string           `json:"turn"`
	EventID  string           `json:"eventId"`
	Kind     string           `json:"kind"`
	Text     string           `json:"text,omitempty"`
	Decision *DecisionPayload `json:"decision,omitempty"`
}

func (f TurnFeedback) validate() error {
	if !nodeIDPattern.MatchString(f.EventID) || !nodeIDPattern.MatchString(f.TurnID) || !validIdentity(f.RunID) {
		return fmt.Errorf("%w: 反馈身份无效", ErrInvalid)
	}
	switch f.Kind {
	case FeedbackProgress, FeedbackFinish, FeedbackFail:
		if f.Decision != nil || validateTaskInput(f.Text) != nil {
			return fmt.Errorf("%w: 请提供不超过 64 KiB 的反馈正文", ErrInvalid)
		}
	case FeedbackDecision:
		if f.Text != "" || f.Decision == nil || validateTaskInput(f.Decision.Question) != nil {
			return fmt.Errorf("%w: 决策请求缺少有效问题", ErrInvalid)
		}
		seen := make(map[string]bool)
		for _, option := range f.Decision.Options {
			if !nodeIDPattern.MatchString(option.ID) || seen[option.ID] || strings.TrimSpace(option.Label) == "" || strings.ContainsRune(option.Label+option.Reason, 0) {
				return fmt.Errorf("%w: 决策选项无效或重复", ErrInvalid)
			}
			seen[option.ID] = true
		}
	default:
		return fmt.Errorf("%w: 不支持的反馈类型", ErrInvalid)
	}
	return nil
}

// 同一事件即便在换轮或运行已结束后也能查回成功；新事件必须仍属于当前投递。
func (s *Store) feedback(ctx context.Context, source nativeInput, f TurnFeedback) (Run, error) {
	if err := f.validate(); err != nil {
		return Run{}, err
	}
	digest, err := digestOf(f)
	if err != nil {
		return Run{}, err
	}
	return s.mutateRun(ctx, f.RunID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		t, err := loadTurnTx(ctx, tx, f.TurnID)
		if err != nil {
			return false, err
		}
		if t.RunID != f.RunID || t.Client != source.Client || t.Scope != source.Scope || t.NativeSession != source.SessionID || t.MessageID != source.MessageID || !t.Delivered {
			return false, fmt.Errorf("%w: 无法确认反馈所属的原生输入", ErrConflict)
		}
		var old string
		err = tx.QueryRowContext(ctx, `SELECT digest FROM flow_feedback WHERE event_id=?`, f.EventID).Scan(&old)
		if err == nil {
			if old != digest {
				return false, fmt.Errorf("%w: 反馈编号已用于不同内容", ErrConflict)
			}
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		step, err := u.target(t)
		if err != nil || taskTerminal(step.Status) || t.Decision != "" || t.Delivery != "" || t.Failed || (t.Ended && f.Kind == FeedbackProgress) {
			return false, fmt.Errorf("%w: 反馈轮次已过期或已提交终结性反馈", ErrConflict)
		}
		switch f.Kind {
		case FeedbackProgress:
			t.Progress = f.Text
		case FeedbackDecision:
			raw, err := json.Marshal(f.Decision)
			if err != nil {
				return false, err
			}
			if len(raw) > MaxContentBytes {
				return false, fmt.Errorf("%w: 决策请求超过 64 KiB", ErrInvalid)
			}
			t.Decision, step.DecisionID = string(raw), f.EventID
		case FeedbackFinish:
			t.Delivery = f.Text
		case FeedbackFail:
			t.Failed, t.FailReason = true, f.Text
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO flow_feedback(event_id,run_id,turn_id,kind,digest,created_at) VALUES (?,?,?,?,?,?)`,
			f.EventID, f.RunID, f.TurnID, f.Kind, digest, u.now); err != nil {
			return false, err
		}
		return true, u.record(ctx, tx, t)
	})
}
