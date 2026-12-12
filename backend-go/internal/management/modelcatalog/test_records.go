package modelcatalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

var ErrInvalidTestRecord = errors.New("无效的快捷测试记录")

type TestTelemetry struct {
	TTFTMs          *float64 `json:"ttftMs"`
	TotalMs         float64  `json:"totalMs"`
	OutputTokens    *int64   `json:"outputTokens"`
	TokensPerSecond *float64 `json:"tokensPerSecond"`
	ReasoningTokens *int64   `json:"reasoningTokens"`
}

// TestRecord 只保存测试结论、计时与必要的候选摘要，不保存提示词、模型正文或凭据。
type TestRecord struct {
	Protocol  string          `json:"protocol"`
	ChannelID string          `json:"channelId"`
	Model     string          `json:"model"`
	Effort    string          `json:"effort"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	Telemetry *TestTelemetry  `json:"telemetry,omitempty"`
	TestedAt  int64           `json:"testedAt"`
	Analysis  json.RawMessage `json:"analysis,omitempty"`
	Detail    string          `json:"detail,omitempty"`
	TaskID    string          `json:"taskId,omitempty"`
	Source    string          `json:"source,omitempty"`
}

type TestStore struct{ db *sql.DB }

func OpenTestStore(ctx context.Context, path string) (*TestStore, error) {
	db, err := sqlitedb.Open(path)
	if err != nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS model_tests (
		protocol TEXT NOT NULL, channel_id TEXT NOT NULL, model TEXT NOT NULL,
		effort TEXT NOT NULL, kind TEXT NOT NULL, record TEXT NOT NULL,
		PRIMARY KEY (protocol, channel_id, model, effort, kind)
	)`)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("初始化快捷测试存储: %w", err), db.Close())
	}
	return &TestStore{db: db}, nil
}

func (s *TestStore) Close() error { return s.db.Close() }

func (s *TestStore) Save(ctx context.Context, record TestRecord) (TestRecord, error) {
	record.Model = strings.TrimSpace(record.Model)
	if err := validateTestRecord(record); err != nil {
		return TestRecord{}, err
	}
	record.TestedAt = time.Now().UnixMilli()
	data, err := json.Marshal(record)
	if err != nil {
		return TestRecord{}, fmt.Errorf("编码快捷测试记录: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO model_tests (protocol, channel_id, model, effort, kind, record)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (protocol, channel_id, model, effort, kind)
		DO UPDATE SET record = excluded.record`, record.Protocol, record.ChannelID, record.Model, record.Effort, record.Kind, string(data))
	if err != nil {
		return TestRecord{}, fmt.Errorf("保存快捷测试记录: %w", err)
	}
	return record, nil
}

func validateTestRecord(r TestRecord) error {
	if !slices.Contains(config.ChannelKinds(), r.Protocol) || r.ChannelID == "" || r.Model == "" || len(r.Model) > 512 || strings.ContainsAny(r.Model, "\r\n\x00") ||
		!slices.Contains([]string{"", "none", "low", "high", "xhigh", "max"}, r.Effort) ||
		!slices.Contains([]string{"vision", "tools", "thinking", "message", "speed", "reasoning", "images", "embeddings", "decisions", "fingerprint"}, r.Kind) ||
		!slices.Contains([]string{"passed", "failed", "unverified", "error", "cancelled", "running"}, r.Status) {
		return ErrInvalidTestRecord
	}
	if t := r.Telemetry; t != nil {
		if t.TotalMs < 0 || t.TTFTMs != nil && *t.TTFTMs < 0 || t.TokensPerSecond != nil && *t.TokensPerSecond < 0 ||
			t.OutputTokens != nil && *t.OutputTokens < 0 || t.ReasoningTokens != nil && *t.ReasoningTokens < 0 {
			return ErrInvalidTestRecord
		}
	}
	return nil
}

func (s *TestStore) List(ctx context.Context, protocol string) ([]TestRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM model_tests WHERE protocol = ? ORDER BY channel_id, model, effort, kind`, protocol)
	if err != nil {
		return nil, fmt.Errorf("查询快捷测试记录: %w", err)
	}
	return sqlitedb.CollectRows(rows, []TestRecord{}, func(row sqlitedb.Scanner, record *TestRecord) error {
		var data []byte
		if err := row.Scan(&data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, record); err != nil {
			return fmt.Errorf("读取快捷测试记录: %w", err)
		}
		return nil
	})
}
