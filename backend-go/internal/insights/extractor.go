package insights

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type ExtractBatch struct {
	Requests []ExtractedRequest
	Next     ExtractCursor
}

type ExtractSource interface {
	ReadBatch(context.Context, ExtractCursor, time.Time) (ExtractBatch, error)
	ReadReply(context.Context, string) (string, error)
}

type ExtractionStatus struct {
	RequestLogsEnabled  bool   `json:"requestLogsEnabled"`
	LocalHistoryEnabled bool   `json:"localHistoryEnabled"`
	Running             bool   `json:"running"`
	LastRunAt           int64  `json:"lastRunAt"`
	LastSuccessAt       int64  `json:"lastSuccessAt"`
	LastError           string `json:"lastError"`
}

type Extractor struct {
	store   *Store
	source  ExtractSource
	enabled func() bool
	mu      sync.Mutex
	status  ExtractionStatus
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}
}

// StartExtractor 在服务装配后启动；停机取消读取并等待当前事务退出再关库。
func StartExtractor(store *Store, source ExtractSource, enabled func() bool, schedules ...func() config.ScheduleSettings) (*Extractor, error) {
	if store == nil || source == nil || enabled == nil {
		return nil, fmt.Errorf("抽取器缺少存储、日志来源或请求日志设置")
	}
	schedule := config.DefaultScheduleSettings
	if len(schedules) > 0 {
		schedule = schedules[0]
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Extractor{store: store, source: source, enabled: enabled, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go func() {
		defer close(e.done)
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		for {
			e.run(ctx, time.Now())
			timer.Reset(time.Duration(schedule().ExtractionMinutes) * time.Minute)
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-e.wake:
				timer.Stop()
			}
		}
	}()
	return e, nil
}

func (e *Extractor) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Extractor) Close() error {
	e.cancel()
	<-e.done
	return nil
}

func (e *Extractor) Status() ExtractionStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	status := e.status
	status.RequestLogsEnabled = e.enabled()
	_, status.LocalHistoryEnabled = e.source.(LocalSource)
	return status
}

func (e *Extractor) run(ctx context.Context, now time.Time) {
	local, hasLocal := e.source.(LocalSource)
	if (!e.enabled() && !hasLocal) || ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	e.status.Running = true
	e.status.LastRunAt = now.UnixMilli()
	e.mu.Unlock()
	var errs []error
	if e.enabled() {
		errs = append(errs, e.extract(ctx, now))
	}
	if hasLocal {
		revisions, err := e.store.localRevisions(ctx)
		if err == nil {
			err = local.ReadLocal(ctx, revisions, func(session LocalSession) error {
				return e.store.applyLocalSession(ctx, session, now)
			})
		}
		errs = append(errs, err)
	}
	// 本地历史不依赖请求日志开关，也需要在闲置后结束。
	errs = append(errs, e.finishIdleSessions(ctx, now))
	err := errors.Join(errs...)
	e.mu.Lock()
	e.status.Running = false
	if err != nil {
		e.status.LastError = err.Error()
	} else {
		e.status.LastError = ""
		e.status.LastSuccessAt = now.UnixMilli()
	}
	e.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		log.Printf("[Insights-Extract] 抽取会话素材失败: %v", err)
	}
}

func (e *Extractor) extract(ctx context.Context, now time.Time) error {
	// 积压较多时在同一轮内连续消费，直到游标不再前进。
	for ctx.Err() == nil {
		cursor, err := e.store.ExtractCursor(ctx)
		if err != nil {
			return err
		}
		batch, err := e.source.ReadBatch(ctx, cursor, now)
		if err != nil {
			return err
		}
		if err := e.store.ApplyExtractBatch(ctx, batch.Requests, batch.Next); err != nil {
			return err
		}
		if batch.Next == cursor {
			break
		}
	}
	return ctx.Err()
}

type idleSession struct {
	key, lastRequestID, reply string
	localKey                  string
	lastAt                    int64
	turnNumber                int
}

func (e *Extractor) finishIdleSessions(ctx context.Context, now time.Time) error {
	rows, err := e.store.db.QueryContext(ctx, `SELECT s.session_key, s.last_at, s.last_request_id,
		COALESCE(t.turn_no, 0), COALESCE(t.assistant_text, ''), s.local_key
		FROM sessions s LEFT JOIN turns t ON t.session_key=s.session_key AND t.turn_no=(SELECT max(turn_no) FROM turns WHERE session_key=s.session_key)
		WHERE s.ended_at=0 AND s.last_at<=? ORDER BY s.last_at LIMIT 200`, now.Add(-3*time.Hour).UnixMilli())
	if err != nil {
		return fmt.Errorf("读取待结束会话失败: %w", err)
	}
	pending, err := sqlitedb.CollectRows(rows, []idleSession{}, func(row sqlitedb.Scanner, session *idleSession) error {
		return row.Scan(&session.key, &session.lastAt, &session.lastRequestID, &session.turnNumber, &session.reply, &session.localKey)
	})
	if err != nil {
		return err
	}
	// 释放唯一连接后才能读取回复或开启写事务。
	if err := rows.Close(); err != nil {
		return err
	}
	var errs []error
	for _, session := range pending {
		if session.turnNumber > 0 && session.reply == "" && session.localKey == "" {
			// 同一主人轮次可能包含多个工具续轮请求，最终回复属于会话最后一次请求。
			session.reply, err = e.source.ReadReply(ctx, session.lastRequestID)
			if err != nil {
				// 单个会话读不到回复不应阻塞其余会话结束，下一轮会重试。
				errs = append(errs, fmt.Errorf("补全会话 %s 最后回复失败: %w", session.key, err))
				continue
			}
		}
		if err := e.store.finishSession(ctx, session, now.UnixMilli()); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func (s *Store) finishSession(ctx context.Context, session idleSession, endedAt int64) error {
	return sqlitedb.WithWriteTx(ctx, s.db, "Insights", func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE sessions SET ended_at=? WHERE session_key=? AND last_at=? AND last_request_id=? AND ended_at=0`,
			endedAt, session.key, session.lastAt, session.lastRequestID)
		if err != nil {
			return fmt.Errorf("标记会话结束失败: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count > 0 && session.reply != "" && session.turnNumber > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE turns SET assistant_text=? WHERE session_key=? AND turn_no=? AND assistant_text=''`,
				limitReply(session.reply), session.key, session.turnNumber); err != nil {
				return fmt.Errorf("保存会话末轮回复失败: %w", err)
			}
		}
		return nil
	})
}
