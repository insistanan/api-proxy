package modelcatalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

type QuickTestInput struct {
	Kind     string          `json:"kind"`
	Effort   string          `json:"effort"`
	Body     json.RawMessage `json:"body"`
	Expected json.RawMessage `json:"expected,omitempty"`
	ToolName string          `json:"toolName,omitempty"`
	View     json.RawMessage `json:"view,omitempty"`
}

type QuickTestPlan struct {
	Protocol  string           `json:"protocol"`
	ChannelID string           `json:"channelId"`
	Model     string           `json:"model"`
	Mode      string           `json:"mode"`
	Inputs    []QuickTestInput `json:"inputs"`
}

type QuickTestResult struct {
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	Detail    string          `json:"detail"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking,omitempty"`
	Calls     []QuickTestCall `json:"calls,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
	Telemetry *TestTelemetry  `json:"telemetry,omitempty"`
}

type QuickTestCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type QuickTestTask struct {
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Plan      QuickTestPlan     `json:"plan"`
	Results   []QuickTestResult `json:"results"`
	Error     string            `json:"error,omitempty"`
	CreatedAt int64             `json:"createdAt"`
	UpdatedAt int64             `json:"updatedAt"`
}

func (s *TestStore) initializeQuickTests(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS quick_test_tasks (
		protocol TEXT NOT NULL, channel_id TEXT NOT NULL, mode TEXT NOT NULL,
		status TEXT NOT NULL, task TEXT NOT NULL,
		PRIMARY KEY (protocol, channel_id, mode)
	)`)
	if err != nil {
		return fmt.Errorf("初始化后台快捷测试: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT task FROM quick_test_tasks WHERE status = 'running'`)
	if err != nil {
		return err
	}
	var interrupted []QuickTestTask
	for rows.Next() {
		var task QuickTestTask
		var data string
		if err := rows.Scan(&data); err != nil {
			return errors.Join(err, rows.Close())
		}
		if err := json.Unmarshal([]byte(data), &task); err != nil {
			return errors.Join(err, rows.Close())
		}
		task.Status, task.Error = "interrupted", "服务重启，任务已中断；已完成结果保留，不自动重发请求。"
		stopQuickTestResults(&task)
		interrupted = append(interrupted, task)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, task := range interrupted {
		if err := s.saveQuickTest(ctx, task); err != nil {
			return err
		}
	}
	return nil
}

func (s *TestStore) saveQuickTest(ctx context.Context, task QuickTestTask) error {
	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO quick_test_tasks (protocol, channel_id, mode, status, task)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (protocol, channel_id, mode)
		DO UPDATE SET status = excluded.status, task = excluded.task`,
		task.Plan.Protocol, task.Plan.ChannelID, task.Plan.Mode, task.Status, string(data))
	if err != nil {
		return fmt.Errorf("保存后台快捷测试: %w", err)
	}
	return nil
}

func (s *TestStore) latestQuickTest(ctx context.Context, protocol, channelID, mode string) (*QuickTestTask, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT task FROM quick_test_tasks WHERE protocol = ? AND channel_id = ? AND mode = ?`, protocol, channelID, mode).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var task QuickTestTask
	if err := json.Unmarshal([]byte(data), &task); err != nil {
		return nil, fmt.Errorf("解析后台快捷测试: %w", err)
	}
	return &task, nil
}
