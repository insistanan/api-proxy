package conversation

import (
	"context"
	"fmt"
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
		case <-r.stopCh:
			return
		case <-r.flushCh:
		case now := <-retry.C:
			if now.Sub(lastCleanup) >= r.cleanupInterval() {
				if err := r.cleanup(); err != nil {
					log.Printf("[Conversation-Cleanup] 清理失败: %v", err)
				}
				lastCleanup = now
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := r.flushStates(ctx); err != nil {
			log.Printf("[Conversation-Flush] 状态未落盘，将重试: %v", err)
		}
		cancel()
	}
}

// 完整记录同步提交；失败时调用方回滚候选，不能交给后台重建。
func (r *Registry) persistLocked(ctx context.Context, rec *Record) error {
	if r.store == nil {
		return nil
	}
	if err := r.store.Upsert(ctx, rec); err != nil {
		return fmt.Errorf("保存对话失败: %w", err)
	}
	rec.stateDirty = false
	rec.PersistenceError = ""
	return nil
}

func (r *Registry) flushStates(ctx context.Context) error {
	if r.store == nil {
		return nil
	}
	if err := r.dbWriteMu.LockContext(ctx); err != nil {
		return err
	}
	defer r.dbWriteMu.Unlock()
	return r.flushStatesLocked(ctx)
}

// dbWriteMu 从取快照到确认一直持有；事务期间释放注册表锁，允许继续 Mark*。
func (r *Registry) flushStatesLocked(ctx context.Context) error {
	if err := r.mu.LockContext(ctx); err != nil {
		return err
	}
	var batch []*Record
	for _, rec := range r.records {
		if rec.stateDirty {
			// UPDATE 只读取值字段和只替换不改写的 LastResolved，不复制提示词、图片与历史。
			snapshot := *rec
			batch = append(batch, &snapshot)
		}
	}
	r.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}

	err := r.store.updateStates(ctx, batch)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, snapshot := range batch {
		rec := r.records[snapshot.ID]
		if rec == nil || rec.stateVersion != snapshot.stateVersion {
			continue
		}
		if err != nil {
			rec.PersistenceError = err.Error()
			continue
		}
		rec.stateDirty = false
		rec.PersistenceError = ""
	}
	r.trimCacheLocked()
	return err
}
