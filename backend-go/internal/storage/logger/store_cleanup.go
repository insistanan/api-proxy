// 日志清理：手动清理和自动分批清理，共用 Store 的写锁与连接。
package logger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

// PurgeOptions 描述一次手动日志清理：全部清空，或按本地日历日清理某一天
// （Date 为 YYYY-MM-DD）。二者必须且只能设置其一。
type PurgeOptions struct {
	All  bool
	Date string
}

// PurgeResult 是手动清理的删除行数统计。
type PurgeResult struct {
	Committed          bool   `json:"committed"`
	CompactionError    string `json:"compactionError,omitempty"`
	DeletedAppLogs     int64  `json:"deletedAppLogs"`
	DeletedTrafficLogs int64  `json:"deletedTrafficLogs"`
	DeletedRequestLogs int64  `json:"deletedRequestLogs"`
}

// cleanupTarget 描述自动清理的一张表：顺序必须与 cleanupBatch、cleanupCeiling、
// cleanupSkipUntil 的下标一致。正文表只能按内容寻址，没有统一的 unix_milli 列。
type cleanupTarget struct {
	name string
	// statement 只给不走摘要索引的表使用；索引表的语句由 deleteExpiredIndexedLogs 生成。
	statement string
	initial   int
	// indexed 为 true 时删除前要同步重建摘要索引。
	indexed bool
}

func cleanupTargets() []cleanupTarget {
	return []cleanupTarget{
		{
			name:      "app_logs",
			statement: `DELETE FROM app_logs WHERE id IN (SELECT id FROM app_logs WHERE unix_milli < ? ORDER BY unix_milli, id LIMIT ?)`,
			initial:   cleanupBatchSize,
		},
		{
			name:    "traffic_logs",
			initial: cleanupShrinkBatch,
			indexed: true,
		},
		{
			name:    "request_logs",
			initial: cleanupShrinkBatch,
			indexed: true,
		},
		{
			// 正文按首次写入时间过期；ORDER BY created_at 让覆盖索引直接给出候选行，
			// 没有可删正文时只走索引范围扫描，不会再把整张正文表读一遍。
			// 还被差分行当作基准引用的正文必须保留，否则还原会失败。
			name: "traffic_bodies",
			statement: `DELETE FROM traffic_bodies WHERE body_hash IN (SELECT b.body_hash FROM traffic_bodies b
				WHERE b.created_at < ? AND NOT EXISTS (SELECT 1 FROM traffic_body_refs r WHERE r.body_hash = b.body_hash)
				AND NOT EXISTS (SELECT 1 FROM traffic_bodies d WHERE d.base_hash = b.body_hash)
				ORDER BY b.created_at LIMIT ?)`,
			initial: cleanupShrinkBatch,
		},
	}
}

func (s *Store) cleanupLoop() {
	defer s.wg.Done()
	timer := time.NewTimer(0)
	defer timer.Stop()
	// 一轮清理可能跨多批，删到追平后再汇总输出一次删除行数，避免每批刷一条日志。
	var roundDeleted int64
	var lastCleanup time.Time
	for {
		select {
		case <-timer.C:
			if !lastCleanup.IsZero() && time.Since(lastCleanup) < s.cleanupInterval() {
				if err := s.refreshBudget(s.storagePolicy()); err != nil {
					s.reportCleanupError(err)
				}
				timer.Reset(time.Minute)
				continue
			}
			more, deleted, err := s.cleanupExpired()
			roundDeleted += deleted
			delay := time.Minute
			if err != nil {
				s.reportCleanupError(err)
				delay = time.Minute
			} else if more {
				delay = 100 * time.Millisecond
			} else {
				lastCleanup = time.Now()
				if roundDeleted > 0 {
					if err := s.checkpointAfterCleanup(); err != nil {
						s.reportCleanupError(err)
					}
					log.Printf("[Logger-Cleanup] 已清理 %d 行过期日志", roundDeleted)
				}
				roundDeleted = 0
				// 增量回收库：每轮清理后截掉少量尾部空闲页，避免文件随删除无界增长。
				// 限于 auto_vacuum=INCREMENTAL；旧库保持原状，等用户决定是否整体 VACUUM。
				if err := s.reclaimFreePages(cleanupVacuumPages); err != nil {
					s.reportCleanupError(err)
				}
			}
			timer.Reset(delay)
		case <-s.done:
			return
		}
	}
}

func (s *Store) cleanupExpired() (bool, int64, error) {
	if s == nil || s.db == nil {
		return false, 0, fmt.Errorf("日志存储不可清理")
	}
	policy := s.storagePolicy()
	if err := validateStoragePolicy(policy); err != nil {
		return false, 0, err
	}
	budgetErr := s.refreshBudget(policy)
	// 写入积压时让写循环先排空，避免自动删除持续争用唯一写连接。
	if s.deferCleanupForWrites() {
		return true, 0, budgetErr
	}
	cutoff := retentionCutoffDays(time.Now(), policy.CallDays).UnixMilli()
	targets := cleanupTargets()
	var (
		more    bool
		deleted int64
		errs    []error
	)
	for i, target := range targets {
		select {
		case <-s.done:
			return more, deleted, nil
		default:
		}
		tableCutoff := cutoff
		if target.name == "app_logs" {
			tableCutoff = retentionCutoffDays(time.Now(), policy.RuntimeDays).UnixMilli()
		}
		again, rows, err := s.cleanupTable(target, tableCutoff, i)
		deleted += rows
		more = more || again
		if err != nil {
			// 一张表卡住不能阻止其他表继续清理，否则一张超时表会拖住整轮。
			errs = append(errs, err)
		}
	}
	again, expired, bodyErr := s.expireTrafficBodies(retentionCutoffDays(time.Now(), policy.BodyDays).UnixMilli())
	more = more || again
	err := errors.Join(append(errs, bodyErr, budgetErr)...)
	s.statusMu.Lock()
	s.maintenance.LastCleanupAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.maintenance.DeletedRows += deleted
	s.maintenance.ExpiredBodies += expired
	s.maintenance.CleanupError = ""
	if err != nil {
		s.maintenance.CleanupError = err.Error()
	}
	s.statusMu.Unlock()
	return more, deleted + expired, err
}

// cleanupTable 删除一张表的一批过期日志，写完或超时后立刻放开写锁。
// 超时只缩小下次批量；中断会回滚当前批，不能把它记成清理失败，否则会每分钟重试同一批并永远没有进度。
func (s *Store) cleanupTable(target cleanupTarget, cutoff int64, table int) (bool, int64, error) {
	if table < 0 || table >= len(s.cleanupBatch) {
		return false, 0, fmt.Errorf("日志清理表序号越界: %d", table)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	if until := s.cleanupSkipUntil[table]; !until.IsZero() && time.Now().Before(until) {
		return false, 0, nil
	}
	batch := s.cleanupBatch[table]
	if batch < 1 {
		batch = target.initial
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	started := time.Now()
	var result sql.Result
	var err error
	if target.indexed {
		result, err = s.deleteExpiredIndexedLogs(ctx, target.name, cutoff, batch)
	} else {
		result, err = s.db.ExecContext(ctx, target.statement, cutoff, batch)
	}
	elapsed := time.Since(started)
	timedOut := isCleanupTimeout(ctx, err)
	if err != nil && !timedOut {
		s.cleanupSkipUntil[table] = started.Add(cleanupRetryInterval)
		s.cleanupErrors[table] = fmt.Errorf("清理 %s 过期日志失败（批量 %d，耗时 %s）: %w",
			target.name, batch, elapsed.Round(time.Millisecond), err)
		return false, 0, s.cleanupErrors[table]
	}
	var affected int64
	if !timedOut {
		affected, err = result.RowsAffected()
		if err != nil {
			return false, 0, fmt.Errorf("读取 %s 清理结果失败: %w", target.name, err)
		}
	}
	next, ceiling, again, giveUp := nextCleanupBatch(batch, s.cleanupCeiling[table], affected, elapsed, timedOut)
	s.cleanupBatch[table] = next
	s.cleanupCeiling[table] = ceiling
	if giveUp {
		// 单行仍超时说明这批语句的代价与行数无关（例如缺索引导致全表扫描），
		// 继续每分钟重试只会重复撞同一根墙，先暂停这张表，让其他表照常清理。
		s.cleanupSkipUntil[table] = started.Add(cleanupRetryInterval)
		s.cleanupErrors[table] = fmt.Errorf("清理 %s 过期日志失败（单批 %d 行仍超时，%s 内不再重试）: %w",
			target.name, batch, cleanupRetryInterval, err)
		return false, 0, s.cleanupErrors[table]
	}
	s.cleanupSkipUntil[table] = time.Time{}
	s.cleanupErrors[table] = nil
	return again, affected, nil
}

// nextCleanupBatch 决定下一批删多少。
// 超时且还能缩小：记为仍有剩余，不视为失败。单行仍超时才放弃。
// 删满且远快于预算时放大，但不超过上次超时的批量。未满一批说明这张表已经追上。
func nextCleanupBatch(batch, ceiling int, affected int64, elapsed time.Duration, timedOut bool) (next, nextCeiling int, more, giveUp bool) {
	if batch < 1 {
		batch = cleanupBatchSize
	}
	if ceiling < 0 {
		ceiling = 0
	}
	if timedOut {
		if batch <= 1 {
			return 1, ceiling, false, true
		}
		next = batch / 2
		if batch > cleanupShrinkBatch {
			next = cleanupShrinkBatch
		}
		if next < 1 {
			next = 1
		}
		return next, batch, true, false
	}
	if affected < int64(batch) {
		return batch, ceiling, false, false
	}
	next = batch
	nextCeiling = ceiling
	if elapsed < cleanupTimeout/4 && batch < cleanupBatchSize {
		grown := batch * 2
		if grown > cleanupBatchSize {
			grown = cleanupBatchSize
		}
		if ceiling == 0 || grown < ceiling {
			next = grown
		}
	}
	return next, nextCeiling, true, false
}

// isCleanupTimeout 判断这次失败是否只是本批预算到点。
// 以 ctx 状态为主：到点后驱动可能返回自己的中断错误，只匹配错误文本会漏判成硬失败。
func isCleanupTimeout(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	// 驱动偶发只返回 SQLITE_INTERRUPT，不带回 context 错误。
	message := err.Error()
	return strings.Contains(message, "SQLITE_INTERRUPT") || strings.Contains(message, "sqlite3_interrupt")
}

func (s *Store) deferCleanupForWrites() bool {
	s.queueMu.Lock()
	deferred := s.queueStatus.PendingEntries > cap(s.queue)/2 || s.queueBytes > maxQueuedLogBytes/2
	s.queueMu.Unlock()
	s.statusMu.Lock()
	s.maintenance.CleanupDeferred = deferred
	s.statusMu.Unlock()
	return deferred
}

// checkpointAfterCleanup 用独立预算写回已提交的 WAL，避免继承回收阶段耗尽的期限。
// PASSIVE 不等待读者；失败保留到状态接口并退避，不影响已经提交的删除。
func (s *Store) checkpointAfterCleanup() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.checkpointSkipUntil) || s.deferCleanupForWrites() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	started := time.Now()
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		s.checkpointSkipUntil = time.Now().Add(cleanupRetryInterval)
		s.checkpointError = fmt.Errorf("日志库 WAL checkpoint 失败（耗时 %s，%s 内不再重试，不影响清理结果）: %w",
			time.Since(started).Round(time.Millisecond), cleanupRetryInterval, err)
		return s.checkpointError
	}
	s.checkpointSkipUntil = time.Time{}
	s.checkpointError = nil
	return nil
}

// cleanupVacuumPages 是每轮自动清理后最多回收的空闲页数；按 4 KiB 页约 4 MiB。
// 分多轮慢慢截尾，避免单次回收长时间占用写连接。
const cleanupVacuumPages = 1024

// reclaimFreePages 在 auto_vacuum=INCREMENTAL 的库上分批截掉尾部空闲页。
// 非增量模式不做任何事，交由用户手动 Compact（整体 VACUUM）处理。
// pages 必须为正：incremental_vacuum(0) 会一次回收全部空闲页。
func (s *Store) reclaimFreePages(pages int) error {
	if pages <= 0 {
		return fmt.Errorf("日志库增量回收页数必须为正: %d", pages)
	}
	if s.autoVacuum != autoVacuumIncremental {
		return nil
	}
	s.mu.Lock()
	reclaimed, err := s.reclaimFreePagesLocked(pages)
	s.mu.Unlock()
	if err != nil || !reclaimed {
		return err
	}
	// 两阶段之间释放写锁，让等待中的日志写入有机会先提交。
	return s.checkpointAfterCleanup()
}

func (s *Store) reclaimFreePagesLocked(pages int) (bool, error) {
	if time.Now().Before(s.vacuumSkipUntil) || s.deferCleanupForWrites() {
		return false, nil
	}
	if s.vacuumBatch > 0 && s.vacuumBatch < pages {
		pages = s.vacuumBatch
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	started := time.Now()
	var free int
	err := s.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free)
	if err != nil {
		err = fmt.Errorf("读取日志库空闲页失败: %w", err)
	} else if free == 0 {
		s.vacuumSkipUntil = time.Time{}
		s.vacuumError = nil
		return false, nil
	} else {
		err = s.incrementalVacuum(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages))
	}
	if isCleanupTimeout(ctx, err) && pages > 1 {
		// 预算耗尽时缩批，下轮继续；记住可用上限，避免每分钟撞同一批量。
		s.vacuumBatch = pages / 2
		return false, nil
	}
	if err != nil {
		s.vacuumSkipUntil = time.Now().Add(cleanupRetryInterval)
		s.vacuumError = fmt.Errorf("日志库增量回收失败（批量 %d 页，耗时 %s，%s 内不再重试）: %w",
			pages, time.Since(started).Round(time.Millisecond), cleanupRetryInterval, err)
		return false, s.vacuumError
	}
	s.vacuumSkipUntil = time.Time{}
	s.vacuumError = nil
	return true, nil
}

// compactionLoop 在后台响应手动清理后的收缩请求；与请求处理解耦，
// 让前端先拿到清理结果，再慢慢回收空闲页。
func (s *Store) compactionLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.done:
			return
		case <-s.compactRequest:
			if err := s.compactPending(); err != nil {
				s.reportCleanupError(err)
			}
		}
	}
}

// requestCompaction 非阻塞地请求一次后台收缩；重复请求合并为一次。
func (s *Store) requestCompaction() {
	if s == nil || s.readOnly || s.compactRequest == nil {
		return
	}
	select {
	case s.compactRequest <- struct{}{}:
	default:
	}
}

func (s *Store) compactPending() error {
	if s.autoVacuum == autoVacuumIncremental {
		return s.compactIncrementalBackground()
	}
	return s.compactFullBackground()
}

// compactIncrementalBackground 分批截断尾部空闲页，批间让出写锁。
// 写入积压或退避导致本轮没有进展时立即返回，留给下一轮清理继续。
func (s *Store) compactIncrementalBackground() error {
	ctx, cancel := s.stopContext()
	defer cancel()
	for ctx.Err() == nil {
		before, err := s.freelistCount()
		if err != nil {
			return err
		}
		if before == 0 {
			return nil
		}
		if err := s.reclaimFreePages(cleanupVacuumPages); err != nil {
			return err
		}
		after, err := s.freelistCount()
		if err != nil {
			return err
		}
		if after >= before {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(10 * time.Millisecond):
		}
	}
	return nil
}

// compactFullBackground 只为旧库整库 VACUUM；写锁在整个 VACUUM 期间仍被占用，
// 但清理请求已经返回，UI 不再等待。失败记录到状态接口并退避一小时。
func (s *Store) compactFullBackground() error {
	ctx, cancel := s.stopContext()
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	free, err := s.freelistCount()
	if err != nil {
		return err
	}
	if free == 0 {
		return nil
	}
	if err := s.compactLocked(ctx); err != nil {
		s.vacuumSkipUntil = time.Now().Add(cleanupRetryInterval)
		s.vacuumError = fmt.Errorf("日志库后台压缩失败（%s 内不再重试）: %w", cleanupRetryInterval, err)
		return s.vacuumError
	}
	s.vacuumSkipUntil = time.Time{}
	s.vacuumError = nil
	return nil
}

// freelistCount 读取空闲页数；用只读连接，避免和写事务争用唯一写连接。
func (s *Store) freelistCount() (int, error) {
	var free int
	if err := s.readDB.QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		return 0, fmt.Errorf("读取日志库空闲页失败: %w", err)
	}
	return free, nil
}

// stopContext 在 Store 关闭时取消，用于结束可能持续较久的后台压缩。
func (s *Store) stopContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// 清理失败属于存储自诊断，直接写 stderr，避免再进一次日志队列。
func (s *Store) reportCleanupError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "[Logger-Cleanup] %v\n", err)
}

// RetentionCutoff 返回“昨天 00:00:00”本地时间。早于该时刻的日志会被删除，
// 因此库里只保留今天与昨天。
func RetentionCutoff(now time.Time) time.Time {
	localNow := now.In(time.Local)
	year, month, day := localNow.Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.Local)
	return today.AddDate(0, 0, -1)
}
