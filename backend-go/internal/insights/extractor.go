package insights

import (
	"context"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/config"
	"log"
	"sync"
	"time"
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
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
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
