package conversation

import (
	"context"
	"log"
	"time"
)

func (r *Registry) cleanupLoop() {
	defer close(r.doneCh)
	retry := time.NewTicker(5 * time.Second)
	defer retry.Stop()
	lastCleanup := time.Now()

	for {
		select {
		case <-retry.C:
			now := time.Now()
			if now.Sub(lastCleanup) >= r.cleanupInterval() {
				if err := r.cleanup(); err != nil {
					log.Printf("[Conversation-Cleanup] 清理失败: %v", err)
				}
				lastCleanup = now
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			r.mu.Lock()
			//nolint:errcheck // retryDirtyLocked 内部已逐条记录日志并保留 dirty 状态待下次重试
			_ = r.retryDirtyLocked(ctx)
			r.trimCacheLocked()
			r.mu.Unlock()
			cancel()
		case <-r.stopCh:
			return
		}
	}
}

func (r *Registry) persistLocked(ctx context.Context, rec *Record) error {
	if r.store == nil || rec == nil {
		return nil
	}
	if err := r.store.Upsert(ctx, rec); err != nil {
		rec.dirty = true
		rec.PersistenceError = err.Error()
		log.Printf("[Conversation] 保存对话失败: %v", err)
		return err
	}
	rec.dirty = false
	rec.PersistenceError = ""
	return nil
}

// persistStateLocked 用于 MarkAttempt/MarkSuccess/MarkFailure/MarkComplete：
// 当记录此前未处于 dirty 状态时走轻量单条 UPDATE，否则退回完整 Upsert 以补齐历史变更。
func (r *Registry) persistStateLocked(ctx context.Context, rec *Record) error {
	if r.store == nil || rec == nil {
		return nil
	}
	if !rec.dirty {
		updated, err := r.store.UpdateState(ctx, rec)
		if err != nil {
			rec.dirty = true
			rec.PersistenceError = err.Error()
			log.Printf("[Conversation] 更新对话状态失败: %v", err)
			return err
		}
		if updated {
			rec.PersistenceError = ""
			return nil
		}
	}
	return r.persistLocked(ctx, rec)
}

// 只重试观测数据的本地写入，不重新发起模型调用。控制操作失败会回滚候选副本。
func (r *Registry) retryDirtyLocked(ctx context.Context) error {
	for _, record := range r.records {
		if record.dirty {
			if err := r.persistLocked(ctx, record); err != nil {
				return err
			}
		}
	}
	return nil
}
