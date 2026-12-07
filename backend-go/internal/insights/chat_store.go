package insights

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

var ErrDailyLimit = errors.New("今天的群聊调用次数已用完")

type ChatMessage struct {
	ID        int64  `json:"id"`
	RoundID   string `json:"roundId"`
	Kind      string `json:"kind"`
	MemberKey string `json:"memberKey"`
	Content   string `json:"content"`
	MediaID   string `json:"mediaId"`
	VisibleAt int64  `json:"visibleAt"`
	CreatedAt int64  `json:"createdAt"`
}
type ChatRound struct {
	ID         string `json:"id"`
	Trigger    string `json:"trigger"`
	Status     string `json:"status"`
	Calls      int    `json:"calls"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
	Error      string `json:"error"`
}

type MessageQuery struct {
	After, Before int64
	Limit         int
}

func (s *Store) Messages(ctx context.Context, q MessageQuery, now time.Time) ([]ChatMessage, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 100 || q.After < 0 || q.Before < 0 || (q.After > 0 && q.Before > 0) {
		return nil, fmt.Errorf("%w: 无效的消息分页参数", ErrInvalidInput)
	}
	where, args := `visible_at<=?`, []any{now.UnixMilli()}
	desc := q.After == 0
	if q.After > 0 {
		where += ` AND id>?`
		args = append(args, q.After)
	}
	if q.Before > 0 {
		where += ` AND id<?`
		args = append(args, q.Before)
	}
	order := "ASC"
	if desc {
		order = "DESC"
	}
	args = append(args, q.Limit)
	messages, err := s.queryMessages(ctx, where+` ORDER BY id `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	if desc {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	return messages, nil
}
func (s *Store) queryMessages(ctx context.Context, where string, args ...any) ([]ChatMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,round_id,kind,member_key,content,media_id,visible_at,created_at FROM chat_messages WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []ChatMessage{}
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.RoundID, &m.Kind, &m.MemberKey, &m.Content, &m.MediaID, &m.VisibleAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}
func validateMedia(image ImageResult) error {
	if len(image.Data) == 0 || len(image.Data) > 10<<20 {
		return fmt.Errorf("图片为空或超过 10 MB")
	}
	switch image.MIME {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return nil
	default:
		return fmt.Errorf("图片格式无效")
	}
}
func (s *Store) saveMedia(ctx context.Context, image ImageResult) (string, error) {
	if err := validateMedia(image); err != nil {
		return "", err
	}
	id, err := newID("media-")
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO media(media_id,mime,bytes,data,created_at) VALUES(?,?,?,?,?)`, id, image.MIME, len(image.Data), image.Data, time.Now().UnixMilli())
	return id, err
}
func (s *Store) Media(ctx context.Context, id string) (ImageResult, error) {
	var image ImageResult
	err := s.db.QueryRowContext(ctx, `SELECT mime,data FROM media WHERE media_id=?`, id).Scan(&image.MIME, &image.Data)
	if err == sql.ErrNoRows {
		return image, ErrNotFound
	}
	return image, err
}
func (s *Service) QueueRound(ctx context.Context) (ChatRound, error) {
	if !s.settings().GroupChat.Enabled {
		return ChatRound{}, fmt.Errorf("%w: 请先启用群聊", ErrInvalidInput)
	}
	round, err := s.store.enqueueRound(ctx, "manual", s.settings().GroupChat.DailyCallLimit, time.Now())
	if err == nil {
		s.wake(wakeChatSpeech)
	}
	return round, err
}
func (s *Store) enqueueRound(ctx context.Context, trigger string, limit int, now time.Time) (ChatRound, error) {
	var round ChatRound
	id, err := newID("round-")
	if err != nil {
		return round, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return round, err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	var used, members int
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT chat_calls FROM daily_usage WHERE day=?),0),(SELECT count(*) FROM members WHERE persona<>''),EXISTS(SELECT 1 FROM chat_rounds WHERE status IN ('pending','running'))`, now.Format("2006-01-02")).Scan(&used, &members, &busy)
	if err != nil {
		return round, err
	}
	if busy {
		return round, ErrConflict
	}
	if used >= limit {
		return round, ErrDailyLimit
	}
	if members < 2 {
		return round, fmt.Errorf("%w: 至少需要两名成员才能聊天，其他成员还在整理日记", ErrInvalidInput)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_rounds(round_id,trigger,status,started_at) VALUES(?,?,'pending',?)`, id, trigger, now.UnixMilli())
	if err != nil {
		return round, err
	}
	round = ChatRound{ID: id, Trigger: trigger, Status: "pending", StartedAt: now.UnixMilli()}
	return round, tx.Commit()
}
func (s *Store) reserveChatCall(ctx context.Context, roundID string, limit int, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	var running bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chat_rounds WHERE round_id=? AND status='running')`, roundID).Scan(&running); err != nil {
		return err
	}
	if !running {
		return ErrConflict
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO daily_usage(day,chat_calls) VALUES(?,1) ON CONFLICT(day) DO UPDATE SET chat_calls=chat_calls+1 WHERE chat_calls<?`, now.Format("2006-01-02"), limit)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrDailyLimit
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_rounds SET calls=calls+1 WHERE round_id=?`, roundID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) releaseChatCall(ctx context.Context, roundID string, reservedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET chat_calls=MAX(0,chat_calls-1) WHERE day=?`, reservedAt.Format("2006-01-02")); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_rounds SET calls=MAX(0,calls-1) WHERE round_id=?`, roundID); err != nil {
		return err
	}
	return tx.Commit()
}
