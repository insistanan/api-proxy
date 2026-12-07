package insights

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type ReviewTask struct {
	ID         string `json:"id"`
	SessionKey string `json:"sessionKey"`
	Trigger    string `json:"trigger"`
	Model      string `json:"model"`
	Status     string `json:"status"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	Error      string `json:"error"`
	Cancelling bool   `json:"cancelling"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
}

type ReviewItem struct {
	Turn     int    `json:"turn"`
	Original string `json:"original"`
	Problem  string `json:"problem"`
	Improved string `json:"improved"`
	Reason   string `json:"reason"`
	Category string `json:"category"`
	Severity string `json:"severity"`
}

type ReviewContent struct {
	Overall   string       `json:"overall"`
	Strengths []string     `json:"strengths"`
	Items     []ReviewItem `json:"items"`
}

type ReviewReport struct {
	SessionKey   string        `json:"sessionKey"`
	TaskID       string        `json:"taskId"`
	Model        string        `json:"model"`
	ChannelName  string        `json:"channelName"`
	TurnsCovered int           `json:"turnsCovered"`
	Content      ReviewContent `json:"content"`
	CreatedAt    int64         `json:"createdAt"`
}

func newID(prefix string) (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(data[:]), nil
}

func (s *Store) EnqueueReview(ctx context.Context, key, model, trigger string) (ReviewTask, error) {
	var task ReviewTask
	if trigger != "manual" && trigger != "auto" {
		return task, fmt.Errorf("%w: 无效的任务触发来源", ErrInvalidInput)
	}
	id, err := newID("review-")
	if err != nil {
		return task, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task, err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	var top string
	var turns int
	err = tx.QueryRowContext(ctx, `SELECT top_model, user_turns FROM sessions WHERE session_key=? AND subagent=0`, key).Scan(&top, &turns)
	if err == sql.ErrNoRows {
		return task, ErrNotFound
	}
	if err != nil {
		return task, err
	}
	if turns == 0 {
		return task, fmt.Errorf("%w: 会话没有可复盘的主人输入", ErrInvalidInput)
	}
	var analysed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_reports WHERE session_key=?)`, key).Scan(&analysed); err != nil {
		return task, err
	}
	if analysed {
		return task, fmt.Errorf("%w: 该会话已完成分析，不再重复分析", ErrConflict)
	}
	if strings.TrimSpace(model) == "" {
		model = top
	}
	if model == "" {
		return task, fmt.Errorf("%w: 请指定复盘模型", ErrInvalidInput)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_tasks WHERE session_key=? AND (status IN ('pending','running') OR (?='auto' AND trigger='auto')))`, key, trigger).Scan(&exists); err != nil {
		return task, err
	}
	if exists {
		return task, ErrConflict
	}
	now := time.Now().UnixMilli()
	task = ReviewTask{ID: id, SessionKey: key, Model: model, Trigger: trigger, Status: "pending", CreatedAt: now, UpdatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO review_tasks(task_id, session_key, trigger, model, status, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`, id, key, trigger, model, task.Status, now, now)
	if err != nil {
		return task, err
	}
	return task, tx.Commit()
}

const reviewTaskColumns = `task_id, session_key, trigger, model, status, done, total, error, cancel_requested, created_at, updated_at`

func scanReviewTask(row interface{ Scan(...any) error }) (ReviewTask, error) {
	var t ReviewTask
	err := row.Scan(&t.ID, &t.SessionKey, &t.Trigger, &t.Model, &t.Status, &t.Done, &t.Total, &t.Error, &t.Cancelling, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) ReviewTasks(ctx context.Context) ([]ReviewTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+reviewTaskColumns+` FROM review_tasks ORDER BY CASE WHEN status IN ('pending','running') THEN 0 ELSE 1 END, created_at DESC, task_id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []ReviewTask{}
	for rows.Next() {
		task, err := scanReviewTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) claimReview(ctx context.Context) (ReviewTask, error) {
	var task ReviewTask
	if _, err := s.db.ExecContext(ctx, `UPDATE review_tasks SET status='cancelled',error='会话已完成分析，跳过重复任务',updated_at=? WHERE status='pending' AND EXISTS(SELECT 1 FROM review_reports WHERE session_key=review_tasks.session_key)`, time.Now().UnixMilli()); err != nil {
		return task, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task, err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	task, err = scanReviewTask(tx.QueryRowContext(ctx, `SELECT `+reviewTaskColumns+` FROM review_tasks WHERE status='pending' AND NOT EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=review_tasks.session_key) AND (trigger='manual' OR EXISTS(SELECT 1 FROM sessions s WHERE s.session_key=review_tasks.session_key AND s.ended_at>0 AND s.last_at<=?)) ORDER BY created_at, task_id LIMIT 1`, time.Now().Add(-3*time.Hour).UnixMilli()))
	if err == sql.ErrNoRows {
		return task, ErrNotFound
	}
	if err != nil {
		return task, err
	}
	if task.Trigger == "auto" {
		if err := tx.QueryRowContext(ctx, `SELECT top_model FROM sessions WHERE session_key=?`, task.SessionKey).Scan(&task.Model); err != nil {
			return task, err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE review_tasks SET status='running', model=?, updated_at=? WHERE task_id=? AND status='pending' AND NOT EXISTS(SELECT 1 FROM review_tasks WHERE status='running')`, task.Model, time.Now().UnixMilli(), task.ID)
	if err != nil {
		return task, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return task, err
	}
	if count != 1 {
		return task, ErrConflict
	}
	task.Status = "running"
	return task, tx.Commit()
}

func (s *Store) Report(ctx context.Context, key string) (ReviewReport, error) {
	var report ReviewReport
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT r.session_key,r.task_id,r.model,r.channel_name,r.turns_covered,r.report_json,r.created_at FROM review_reports r JOIN sessions s USING(session_key) WHERE r.session_key=? AND s.subagent=0`, key).
		Scan(&report.SessionKey, &report.TaskID, &report.Model, &report.ChannelName, &report.TurnsCovered, &raw, &report.CreatedAt)
	if err == sql.ErrNoRows {
		return report, ErrNotFound
	}
	if err != nil {
		return report, err
	}
	if err := json.Unmarshal([]byte(raw), &report.Content); err != nil {
		return report, fmt.Errorf("读取复盘报告失败: %w", err)
	}
	return report, nil
}

func (s *Store) saveReport(ctx context.Context, task ReviewTask, report ReviewReport) error {
	data, err := json.Marshal(report.Content)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	result, err := tx.ExecContext(ctx, `UPDATE review_tasks SET status='completed', done=total, error='', updated_at=? WHERE task_id=? AND status='running' AND cancel_requested=0 AND EXISTS(SELECT 1 FROM sessions WHERE session_key=? AND subagent=0)`, report.CreatedAt, task.ID, task.SessionKey)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO review_reports(session_key,task_id,model,channel_name,turns_covered,report_json,created_at,source_revision)
		VALUES(?,?,?,?,?,?,?,(SELECT local_revision FROM sessions WHERE session_key=?))
		ON CONFLICT(session_key) DO UPDATE SET task_id=excluded.task_id,model=excluded.model,channel_name=excluded.channel_name,turns_covered=excluded.turns_covered,report_json=excluded.report_json,created_at=excluded.created_at,source_revision=excluded.source_revision`, task.SessionKey, task.ID, report.Model, report.ChannelName, report.TurnsCovered, string(data), report.CreatedAt, task.SessionKey)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func validateReview(content ReviewContent, turns []Turn) error {
	if strings.TrimSpace(content.Overall) == "" || content.Strengths == nil || content.Items == nil || len(content.Strengths) > 3 {
		return fmt.Errorf("复盘缺少整体评价、亮点或问题数组，或亮点超过 3 条")
	}
	byNumber := make(map[int]string, len(turns))
	for _, turn := range turns {
		byNumber[turn.Number] = turn.UserText
	}
	for _, item := range content.Items {
		text, exists := byNumber[item.Turn]
		if !exists || item.Original == "" || !strings.Contains(text, item.Original) || utf8.RuneCountInString(item.Original) > 200 {
			return fmt.Errorf("复盘引用未通过第 %d 轮原文校验", item.Turn)
		}
		if strings.TrimSpace(item.Problem) == "" || strings.TrimSpace(item.Improved) == "" || strings.TrimSpace(item.Reason) == "" {
			return fmt.Errorf("第 %d 轮问题缺少必填字段", item.Turn)
		}
		switch item.Category {
		case "goal", "context", "constraint", "acceptance", "scope", "contradiction", "repeat", "guess":
		default:
			return fmt.Errorf("无效的问题分类 %q", item.Category)
		}
		switch item.Severity {
		case "high", "medium", "low":
		default:
			return fmt.Errorf("无效的严重程度 %q", item.Severity)
		}
	}
	return nil
}
