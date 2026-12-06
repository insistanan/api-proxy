package insights

import (
	"context"
	"fmt"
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
	RequestLogsEnabled bool   `json:"requestLogsEnabled"`
	Running            bool   `json:"running"`
	LastRunAt          int64  `json:"lastRunAt"`
	LastSuccessAt      int64  `json:"lastSuccessAt"`
	LastError          string `json:"lastError"`
}

type Extractor struct {
	store   *Store
	source  ExtractSource
	enabled func() bool
	mu      sync.Mutex
	status  ExtractionStatus
	cancel  context.CancelFunc
	done    chan struct{}
}

// StartExtractor 在服务装配后启动；停机取消读取并等待当前事务退出再关库。
func StartExtractor(store *Store, source ExtractSource, enabled func() bool) (*Extractor, error) {
	if store == nil || source == nil || enabled == nil {
		return nil, fmt.Errorf("抽取器缺少存储、日志来源或请求日志设置")
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Extractor{store: store, source: source, enabled: enabled, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(e.done)
		ticker := time.NewTicker(2 * time.Minute)
		defer ticker.Stop()
		for {
			e.run(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return e, nil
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
	return status
}

func (e *Extractor) run(ctx context.Context, now time.Time) {
	if !e.enabled() || ctx.Err() != nil {
		return
	}
	e.mu.Lock()
	e.status.Running = true
	e.status.LastRunAt = now.UnixMilli()
	e.mu.Unlock()
	err := e.extract(ctx, now)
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
	return e.finishIdleSessions(ctx, now)
}
