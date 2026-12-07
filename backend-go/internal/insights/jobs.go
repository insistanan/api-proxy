package insights

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"time"
)

type Job struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	Error       string `json:"error"`
	AttemptedAt int64  `json:"attemptedAt"`
}

func (s *Store) enqueueJob(ctx context.Context, id, kind, target string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO jobs(job_id,kind,target,status) VALUES(?,?,?,'pending') ON CONFLICT(job_id) DO NOTHING`, id, kind, target)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
func (s *Store) claimJob(ctx context.Context, kind string) (Job, error) {
	var job Job
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET status='completed',error='会话已完成分析，跳过重复任务' WHERE kind='summary' AND status='pending' AND EXISTS(SELECT 1 FROM summaries WHERE session_key=jobs.target AND status='completed')`); err != nil {
		return job, err
	}
	// 单个 UPDATE 在清空事务前后只会取得仍存在的任务，删除后不能调用模型。
	err := s.db.QueryRowContext(ctx, `UPDATE jobs SET status='running',error='',attempted_at=? WHERE job_id=(SELECT j.job_id FROM jobs j LEFT JOIN sessions s ON s.session_key=j.target WHERE j.kind=? AND j.status='pending'
		AND (j.kind<>'summary' OR (s.subagent=0 AND s.ended_at>0 AND s.last_at<=? AND NOT EXISTS(SELECT 1 FROM summaries u WHERE u.session_key=j.target AND u.status='completed')))
		ORDER BY (SELECT count(*) FROM summaries u WHERE u.member_key=s.member_key AND u.status='completed'),j.attempted_at,j.job_id LIMIT 1) AND status='pending'
		AND ((kind='summary' AND EXISTS(SELECT 1 FROM sessions WHERE session_key=jobs.target AND subagent=0))
		OR (kind IN ('persona','avatar') AND EXISTS(SELECT 1 FROM members WHERE member_key=jobs.target))) RETURNING job_id,kind,target,status,error,attempted_at`, time.Now().UnixMilli(), kind, time.Now().Add(-3*time.Hour).UnixMilli()).
		Scan(&job.ID, &job.Kind, &job.Target, &job.Status, &job.Error, &job.AttemptedAt)
	if err == sql.ErrNoRows {
		return job, ErrNotFound
	}
	return job, err
}
func (s *Store) finishJob(ctx context.Context, job Job, taskErr error, redact func(string) string) error {
	status, message := "completed", ""
	if taskErr != nil {
		status, message = "failed", redact(taskErr.Error())
		if errors.Is(taskErr, upstreamcontrol.ErrBackgroundBusy) {
			status, message = "pending", "等待上游空闲"
		}
		if ctx.Err() != nil {
			status = "interrupted"
		}
	}
	_, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE jobs SET status=?,error=CASE WHEN ?='' THEN error ELSE ? END WHERE job_id=? AND status='running'`, status, message, message, job.ID)
	return err
}
func (s *Store) Jobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,kind,target,status,error,attempted_at FROM jobs WHERE kind IN ('summary','persona','avatar') AND status IN ('failed','interrupted') ORDER BY attempted_at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.ID, &job.Kind, &job.Target, &job.Status, &job.Error, &job.AttemptedAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
func (s *Service) RetryJob(ctx context.Context, id string) error {
	if !s.settings().GroupChat.Enabled {
		return fmt.Errorf("%w: 请先启用群聊", ErrInvalidInput)
	}
	result, err := s.store.db.ExecContext(ctx, `UPDATE jobs SET status='pending',error='' WHERE job_id=? AND kind IN ('summary','persona','avatar') AND status IN ('failed','interrupted')`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	s.wake(wakeChatJobs)
	return nil
}
