package insights

import (
	"context"
	"errors"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

var (
	ErrInvalidConfirmation = errors.New("清空确认文字不匹配")
	ErrBusy                = errors.New("存在运行中的复盘、群聊或后台任务，请完成或取消后再清空")
)

// ClearMaterials 保留抽取位置、local_revisions 和群聊内容，防止旧日志和未变化的本地历史被重新收录。
func (s *Store) ClearMaterials(ctx context.Context, confirmation string) error {
	if confirmation != "清空素材" {
		return fmt.Errorf("%w，请输入「清空素材」", ErrInvalidConfirmation)
	}
	return s.clear(ctx, []string{
		`DELETE FROM turns`,
		`DELETE FROM session_models`,
		`DELETE FROM review_reports`,
		`DELETE FROM review_tasks`,
		`DELETE FROM profile`,
		`DELETE FROM summaries`,
		`UPDATE members SET persona_summary_count = 0`,
		`DELETE FROM jobs`,
		`DELETE FROM sessions`,
	})
}

// ClearChat 不重置当日预算；保留的会话摘要仍可供后续人设生成使用。
func (s *Store) ClearChat(ctx context.Context, confirmation string) error {
	if confirmation != "清空群聊" {
		return fmt.Errorf("%w，请输入「清空群聊」", ErrInvalidConfirmation)
	}
	return s.clear(ctx, []string{
		`DELETE FROM chat_messages`,
		`DELETE FROM chat_rounds`,
		`DELETE FROM members`,
		`DELETE FROM media`,
		`DELETE FROM jobs WHERE kind IN ('persona', 'avatar')`,
		`DELETE FROM meta WHERE key LIKE 'chat\_%' ESCAPE '\'`,
	})
}

func (s *Store) clear(ctx context.Context, statements []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始清空事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Insights")
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM review_tasks WHERE status = 'running') OR
		EXISTS(SELECT 1 FROM chat_rounds WHERE status = 'running') OR
		EXISTS(SELECT 1 FROM profile WHERE status = 'running') OR
		EXISTS(SELECT 1 FROM jobs WHERE status = 'running')`).Scan(&busy); err != nil {
		return fmt.Errorf("检查素材任务状态失败: %w", err)
	}
	if busy {
		return ErrBusy
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("清空对话数据失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交清空事务失败: %w", err)
	}
	return nil
}
