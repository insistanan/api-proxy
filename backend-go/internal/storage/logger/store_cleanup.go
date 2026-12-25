// 日志维护：自动清理、手动清理、空间回收、预算与存储状态。

package logger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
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
	if s.db == nil {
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
	if s.readOnly || s.compactRequest == nil {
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

// dayTables 是手动清理与日期枚举要覆盖的全部日志表。
var dayTables = []string{"app_logs", "traffic_logs", "request_logs"}

// LocalDayRange 返回某个本地日历日 [00:00:00, 次日 00:00) 的 unix 毫秒区间。
// date 必须为 YYYY-MM-DD；非法格式直接报错，不做静默兜底。
func LocalDayRange(date string) (int64, int64, error) {
	trimmed := strings.TrimSpace(date)
	parsed, err := time.ParseInLocation("2006-01-02", trimmed, time.Local)
	if err != nil {
		return 0, 0, fmt.Errorf("无效的日期 %q（应为 YYYY-MM-DD）: %w", date, err)
	}
	start := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.Local)
	return start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli(), nil
}

// ListAvailableDates 汇总三张日志表的本地日历日与记录数，按日期倒序返回。
func (s *Store) ListAvailableDates(ctx context.Context) ([]AvailableDate, error) {
	if s == nil {
		return nil, nil
	}
	counts := make(map[string]int64)
	for _, table := range dayTables {
		rows, err := s.readDB.QueryContext(ctx,
			`SELECT strftime('%Y-%m-%d', datetime(unix_milli / 1000, 'unixepoch', 'localtime')) AS day, COUNT(*) FROM `+table+` GROUP BY day`)
		if err != nil {
			return nil, fmt.Errorf("统计日志日期失败: %w", err)
		}
		if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
			var day sql.NullString
			var count int64
			if err := row.Scan(&day, &count); err != nil {
				return err
			}
			if day.Valid && day.String != "" {
				counts[day.String] += count
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	result := make([]AvailableDate, 0, len(counts))
	for date, count := range counts {
		result = append(result, AvailableDate{Date: date, Count: count})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Date > result[j].Date })
	return result, nil
}

// logTables 是清理全部时需要重建的日志表；触发器和索引随表一起重建。
var logTables = []string{
	"app_logs", "traffic_logs", "request_logs",
	"traffic_bodies", "traffic_body_refs", "traffic_body_state",
	"log_tool_observations", "availability_samples",
	"log_request_index", "log_index_state",
}

// purgeDayBatch 是按天清理时每个事务删除的最大行数，避免长事务撑大 WAL。
const purgeDayBatch = 2000

// Purge 按全部或单个本地日历日删除日志。
// 全部清理直接重建日志表（等价 TRUNCATE），不再逐行删除并执行触发器；
// 按天清理分批提交；空间收缩统一交给后台任务，请求只等待删除完成。
func (s *Store) Purge(ctx context.Context, opts PurgeOptions) (PurgeResult, error) {
	var result PurgeResult
	if s == nil {
		return result, fmt.Errorf("日志存储不可用")
	}
	if s.readOnly {
		return result, fmt.Errorf("日志存储只读，无法清理")
	}
	if opts.All == (opts.Date != "") {
		return result, fmt.Errorf("清理范围必须且只能指定一项：all 或 date")
	}
	if err := s.FlushContext(ctx); err != nil {
		return result, fmt.Errorf("清理前排空日志队列失败: %w", err)
	}
	var err error
	if opts.All {
		result, err = s.resetLogTables(ctx)
	} else {
		result, err = s.purgeDay(ctx, opts.Date)
	}
	if err != nil {
		return result, err
	}
	s.statusMu.Lock()
	s.maintenance.DeletedRows += result.DeletedAppLogs + result.DeletedTrafficLogs + result.DeletedRequestLogs
	s.maintenance.LastCleanupAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.statusMu.Unlock()
	s.requestCompaction()
	return result, nil
}

// resetLogTables 丢弃并重建全部日志表：页释放是整表操作，不逐行触发删除逻辑，
// 也不会把整库改动写进 WAL。行数仅用于返回清理统计。
func (s *Store) resetLogTables(ctx context.Context) (PurgeResult, error) {
	var result PurgeResult
	counters := []struct {
		table string
		field *int64
	}{
		{"app_logs", &result.DeletedAppLogs},
		{"traffic_logs", &result.DeletedTrafficLogs},
		{"request_logs", &result.DeletedRequestLogs},
	}
	// 行数只用于返回统计；用只读连接在拿写锁前算，避免整表扫描占住写入。
	for _, item := range counters {
		if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+item.table).Scan(item.field); err != nil {
			return result, fmt.Errorf("统计 %s 清理行数失败: %w", item.table, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	for _, table := range logTables {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return result, fmt.Errorf("删除日志表 %s 失败: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("提交日志清理事务失败: %w", err)
	}
	if err := initLogSchema(s.db); err != nil {
		return result, fmt.Errorf("重建日志表失败: %w", err)
	}
	result.Committed = true
	return result, nil
}

// purgeDay 分批删除某个本地日历日的日志；每批独立提交，写锁只占一批的时间。
func (s *Store) purgeDay(ctx context.Context, date string) (PurgeResult, error) {
	var result PurgeResult
	start, end, err := LocalDayRange(date)
	if err != nil {
		return result, err
	}
	counters := []*int64{&result.DeletedAppLogs, &result.DeletedTrafficLogs, &result.DeletedRequestLogs}
	for i, table := range dayTables {
		maxID, err := s.tableMaxID(ctx, table)
		if err != nil {
			return result, err
		}
		deleted, err := s.deleteDayRows(ctx, table, maxID, start, end, i > 0)
		if err != nil {
			return result, err
		}
		*counters[i] = deleted
	}
	result.Committed = true
	// 正文回收失败不影响已经提交的删除，错误通过存储状态与清理结果返回。
	if err := s.deleteUnreferencedBodies(ctx); err != nil {
		result.CompactionError = err.Error()
	}
	return result, nil
}

// tableMaxID 固定本次清理的行范围；清理当天时写入的新行不会被无限追上。
func (s *Store) tableMaxID(ctx context.Context, table string) (int64, error) {
	var id int64
	if err := s.readDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+table).Scan(&id); err != nil {
		return 0, fmt.Errorf("读取 %s 最大 ID 失败: %w", table, err)
	}
	return id, nil
}

// deleteDayRows 用主键游标分页删除，避免 OFFSET；indexed 为 true 时同步重建摘要索引。
func (s *Store) deleteDayRows(ctx context.Context, table string, maxID, start, end int64, indexed bool) (int64, error) {
	var total int64
	lastID := int64(0)
	for lastID < maxID {
		affected, upper, err := s.deleteDayBatch(ctx, table, lastID, maxID, start, end, indexed)
		if err != nil {
			return total, err
		}
		if affected == 0 {
			return total, nil
		}
		total += affected
		lastID = upper
		if affected < purgeDayBatch {
			return total, nil
		}
	}
	return total, nil
}

func (s *Store) deleteDayBatch(ctx context.Context, table string, after, maxID, start, end int64, indexed bool) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 差分层缓存可能指向本批删掉的正文基准，删除前先失效。
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, after, fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	window := `id > ? AND id <= ? AND unix_milli >= ? AND unix_milli < ?`
	var upper sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(id) FROM (SELECT id FROM `+table+` WHERE `+window+` ORDER BY id LIMIT ?)`,
		after, maxID, start, end, purgeDayBatch).Scan(&upper); err != nil {
		return 0, after, fmt.Errorf("读取 %s 待清理行失败: %w", table, err)
	}
	if !upper.Valid {
		return 0, after, nil
	}
	var outcome sql.Result
	if indexed {
		outcome, err = deleteIndexedLogRows(ctx, tx, table, window, after, upper.Int64, start, end)
	} else {
		outcome, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+window, after, upper.Int64, start, end)
	}
	if err != nil {
		return 0, after, fmt.Errorf("清理 %s 失败: %w", table, err)
	}
	affected, err := outcome.RowsAffected()
	if err != nil {
		return 0, after, fmt.Errorf("读取 %s 清理结果失败: %w", table, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, after, fmt.Errorf("提交日志清理事务失败: %w", err)
	}
	return affected, upper.Int64, nil
}

// deleteUnreferencedBodies 删除不再被引用、也不是差分基准的正文。
// 差分基准要等引用它的差分行先消失，所以循环到没有可删正文为止。
func (s *Store) deleteUnreferencedBodies(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	for {
		outcome, err := tx.ExecContext(ctx, `DELETE FROM traffic_bodies
			WHERE NOT EXISTS (SELECT 1 FROM traffic_body_refs r WHERE r.body_hash = traffic_bodies.body_hash)
			AND NOT EXISTS (SELECT 1 FROM traffic_bodies d WHERE d.base_hash = traffic_bodies.body_hash)`)
		if err != nil {
			return fmt.Errorf("清理无引用正文失败: %w", err)
		}
		deleted, err := outcome.RowsAffected()
		if err != nil {
			return fmt.Errorf("读取无引用正文清理结果失败: %w", err)
		}
		if deleted == 0 {
			return tx.Commit()
		}
	}
}

// 空闲页回收模式：0=无，1=完整，2=增量。
const autoVacuumIncremental = 2

// Compact 仅回收磁盘空间；重试压缩不会删除清理后新产生的日志。
func (s *Store) Compact(ctx context.Context) error {
	if s == nil || s.readOnly {
		return fmt.Errorf("日志存储不可写，无法压缩")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked(ctx)
}

func (s *Store) compactLocked(ctx context.Context) error {
	if s.autoVacuum == autoVacuumIncremental {
		if err := s.incrementalVacuum(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return err
		}
	}
	// 增量回收写入 WAL，回收之后 checkpoint 才会缩小主文件。
	var busy, logFrames, checkpointed int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("日志库 checkpoint 失败: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("日志库仍被读取占用，checkpoint 未完成")
	}
	if s.autoVacuum != autoVacuumIncremental {
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return fmt.Errorf("日志库 VACUUM 失败: %w", err)
		}
	}
	return nil
}

// incrementalVacuum 每回收一页就返回一行，必须迭代完成；Exec 只执行第一步。
func (s *Store) incrementalVacuum(ctx context.Context, query string) error {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("日志库增量回收失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("日志库增量回收失败: %w", err)
	}
	return nil
}

type BudgetEvent struct {
	Timestamp   string `json:"timestamp"`
	Paused      bool   `json:"paused"`
	UsedBytes   int64  `json:"usedBytes"`
	BudgetBytes int64  `json:"budgetBytes"`
}

type MaintenanceStatus struct {
	CleanupDeferred bool   `json:"cleanupDeferred"`
	LastCleanupAt   string `json:"lastCleanupAt,omitempty"`
	DeletedRows     int64  `json:"deletedRows"`
	ExpiredBodies   int64  `json:"expiredBodies"`
	CleanupError    string `json:"cleanupError,omitempty"`
	BudgetError     string `json:"budgetError,omitempty"`
}

type StorageStatus struct {
	Queue             QueueStatus       `json:"queue"`
	Policy            StoragePolicy     `json:"policy"`
	UsedBytes         int64             `json:"usedBytes"`
	FreeBytes         int64             `json:"freeBytes"`
	DatabaseBytes     int64             `json:"databaseBytes"`
	WALBytes          int64             `json:"walBytes"`
	BodyCapturePaused bool              `json:"bodyCapturePaused"`
	WriteError        string            `json:"writeError,omitempty"`
	Maintenance       MaintenanceStatus `json:"maintenance"`
	BudgetEvents      []BudgetEvent     `json:"budgetEvents"`
}

// QueueStatus 为本次启动累计状态，Pending 包含正在处理的写入批次。
type QueueStatus struct {
	PendingEntries     int    `json:"pendingEntries"`
	PendingBytes       int    `json:"pendingBytes"`
	CapacityEntries    int    `json:"capacityEntries"`
	CapacityBytes      int    `json:"capacityBytes"`
	AcceptedWrites     uint64 `json:"acceptedWrites"`
	RejectedWrites     uint64 `json:"rejectedWrites"`
	LastRejectedAt     string `json:"lastRejectedAt,omitempty"`
	LastRejectedError  string `json:"lastRejectedError,omitempty"`
	WriteFailures      uint64 `json:"writeFailures"`
	LastWriteFailureAt string `json:"lastWriteFailureAt,omitempty"`
	WriteRecoveries    uint64 `json:"writeRecoveries"`
	LastRecoveryAt     string `json:"lastRecoveryAt,omitempty"`
}

func databaseUsage(ctx context.Context, db *sql.DB) (used, free int64, err error) {
	var pages, unused, size int64
	err = db.QueryRowContext(ctx, `SELECT page_count, freelist_count, page_size FROM pragma_page_count(), pragma_freelist_count(), pragma_page_size()`).Scan(&pages, &unused, &size)
	if err != nil {
		return 0, 0, fmt.Errorf("读取日志数据库占用失败: %w", err)
	}
	return (pages - unused) * size, unused * size, nil
}

func logFileSize(path string, optional bool) (int64, error) {
	info, err := os.Stat(path)
	if optional && os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取日志文件大小失败: %w", err)
	}
	return info.Size(), nil
}

func (s *Store) GetStorageStatus(ctx context.Context) (StorageStatus, error) {
	var result StorageStatus
	if s == nil || s.readDB == nil {
		return result, fmt.Errorf("日志存储尚未初始化")
	}
	result.Policy = s.storagePolicy()
	var err error
	result.UsedBytes, result.FreeBytes, err = databaseUsage(ctx, s.readDB)
	if err != nil {
		return result, err
	}
	if s.dbPath != ":memory:" {
		result.DatabaseBytes, err = logFileSize(s.dbPath, false)
		if err != nil {
			return result, err
		}
		result.WALBytes, err = logFileSize(s.dbPath+"-wal", true)
		if err != nil {
			return result, err
		}
	}
	s.statusMu.Lock()
	result.BodyCapturePaused = s.budgetPaused
	result.Maintenance = s.maintenance
	result.BudgetEvents = append([]BudgetEvent{}, s.budgetEvents...)
	s.statusMu.Unlock()
	s.mu.Lock()
	var cleanupErrors []error
	for index, failure := range s.cleanupErrors {
		if failure != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("%w；下次尝试 %s", failure, s.cleanupSkipUntil[index].Format(time.RFC3339)))
		}
	}
	if s.bodyCleanupError != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("%w；下次尝试 %s", s.bodyCleanupError, s.bodyCleanupSkipUntil.Format(time.RFC3339)))
	}
	if s.vacuumError != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("%w；下次尝试 %s", s.vacuumError, s.vacuumSkipUntil.Format(time.RFC3339)))
	}
	if s.checkpointError != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("%w；下次尝试 %s", s.checkpointError, s.checkpointSkipUntil.Format(time.RFC3339)))
	}
	s.mu.Unlock()
	if failure := errors.Join(cleanupErrors...); failure != nil {
		if result.Maintenance.CleanupError != "" {
			result.Maintenance.CleanupError += "；"
		}
		result.Maintenance.CleanupError += failure.Error()
	}
	s.queueMu.Lock()
	result.Queue = s.queueStatus
	result.Queue.PendingBytes = s.queueBytes
	result.Queue.CapacityEntries = cap(s.queue)
	result.Queue.CapacityBytes = maxQueuedLogBytes
	if s.writeErr != nil {
		result.WriteError = s.writeErr.Error()
	}
	s.queueMu.Unlock()
	return result, nil
}

// refreshBudget 由清理循环每分钟检查。预算是软上限；已开始请求沿用入口快照。
// 降至预算的 90% 后恢复，避免在阈值附近反复切换。事件持久化到运行日志。
func (s *Store) refreshBudget(policy StoragePolicy) error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	used, _, err := databaseUsage(ctx, s.readDB)
	s.statusMu.Lock()
	if err != nil {
		s.maintenance.BudgetError = err.Error()
		s.statusMu.Unlock()
		return err
	}
	s.maintenance.BudgetError = ""
	budget := int64(policy.BudgetMB) << 20
	paused := s.budgetPaused
	next := budgetShouldPause(used, budget, paused)
	s.budgetPaused = next
	if next == paused {
		s.statusMu.Unlock()
		return nil
	}
	at := time.Now().UTC()
	event := BudgetEvent{Timestamp: at.Format(time.RFC3339Nano), Paused: next, UsedBytes: used, BudgetBytes: budget}
	s.budgetEvents = append(s.budgetEvents, event)
	if len(s.budgetEvents) > 20 {
		s.budgetEvents = s.budgetEvents[len(s.budgetEvents)-20:]
	}
	s.statusMu.Unlock()
	message := fmt.Sprintf("日志预算限制解除：占用 %d 字节，预算 %d 字节；新请求按采集配置记录正文", used, budget)
	if next {
		message = fmt.Sprintf("日志预算触发，正文采集降为元数据：占用 %d 字节，预算 %d 字节；在途请求沿用原快照", used, budget)
	}
	return s.RecordRuntimeLog(at, "Logger-Budget", message)
}

func budgetShouldPause(used, budget int64, paused bool) bool {
	return budget > 0 && (used >= budget || (paused && used > budget*9/10))
}

// expireTrafficBodies 只移除正文与头部，保留生命周期、调用摘要及明确工具 ID 索引。
// 去重正文仍被新记录引用时继续保留；删除引用与设置 expired 必须同事务完成。
func (s *Store) expireTrafficBodies(cutoff int64) (bool, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	if time.Now().Before(s.bodyCleanupSkipUntil) {
		return false, 0, nil
	}
	batch := s.bodyCleanupBatch
	if batch == 0 {
		batch = cleanupShrinkBatch
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.bodyCleanupFailure(ctx, batch, err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	rows, err := tx.QueryContext(ctx, `SELECT t.id, COALESCE(r.body_hash, '') FROM traffic_body_state bs
		JOIN traffic_logs t ON t.id = bs.traffic_id
		LEFT JOIN traffic_body_refs r ON r.traffic_id = t.id
		WHERE bs.state IN ('stored', 'truncated', 'summary') AND bs.unix_milli < ? ORDER BY bs.unix_milli, bs.traffic_id LIMIT ?`, cutoff, batch)
	if err != nil {
		return s.bodyCleanupFailure(ctx, batch, err)
	}
	type bodyRow struct {
		id   int64
		hash string
	}
	bodies, err := sqlitedb.CollectRows(rows, []bodyRow(nil), func(row sqlitedb.Scanner, body *bodyRow) error {
		return row.Scan(&body.id, &body.hash)
	})
	if err != nil {
		return s.bodyCleanupFailure(ctx, batch, err)
	}
	if len(bodies) > 0 {
		clearTrafficStmt, err := tx.PrepareContext(ctx, `UPDATE traffic_logs SET body = '', headers_json = '' WHERE id = ?`)
		if err != nil {
			return s.bodyCleanupFailure(ctx, batch, err)
		}
		defer func() { _ = clearTrafficStmt.Close() }()
		expireStateStmt, err := tx.PrepareContext(ctx, `UPDATE traffic_body_state SET state = 'expired' WHERE traffic_id = ?`)
		if err != nil {
			return s.bodyCleanupFailure(ctx, batch, err)
		}
		defer func() { _ = expireStateStmt.Close() }()
		var delRefStmt, delBodyStmt *sql.Stmt
		defer func() {
			if delRefStmt != nil {
				_ = delRefStmt.Close()
			}
			if delBodyStmt != nil {
				_ = delBodyStmt.Close()
			}
		}()
		for _, body := range bodies {
			if _, err = clearTrafficStmt.ExecContext(ctx, body.id); err != nil {
				return s.bodyCleanupFailure(ctx, batch, err)
			}
			if _, err = expireStateStmt.ExecContext(ctx, body.id); err != nil {
				return s.bodyCleanupFailure(ctx, batch, err)
			}
			if body.hash == "" {
				continue
			}
			if delRefStmt == nil {
				delRefStmt, err = tx.PrepareContext(ctx, `DELETE FROM traffic_body_refs WHERE traffic_id = ?`)
				if err != nil {
					return s.bodyCleanupFailure(ctx, batch, err)
				}
			}
			if _, err = delRefStmt.ExecContext(ctx, body.id); err != nil {
				return s.bodyCleanupFailure(ctx, batch, err)
			}
			if delBodyStmt == nil {
				delBodyStmt, err = tx.PrepareContext(ctx, deleteUnreferencedBodySQL)
				if err != nil {
					return s.bodyCleanupFailure(ctx, batch, err)
				}
			}
			if err = deleteUnreferencedBodyStmt(ctx, delBodyStmt, body.hash); err != nil {
				return s.bodyCleanupFailure(ctx, batch, err)
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return s.bodyCleanupFailure(ctx, batch, err)
	}
	s.bodyCleanupSkipUntil = time.Time{}
	s.bodyCleanupError = nil
	return len(bodies) == batch, int64(len(bodies)), nil
}

const deleteUnreferencedBodySQL = `DELETE FROM traffic_bodies WHERE body_hash = ?
	AND NOT EXISTS (SELECT 1 FROM traffic_body_refs WHERE body_hash = ?)
	AND NOT EXISTS (SELECT 1 FROM traffic_bodies d WHERE d.base_hash = ?)
	RETURNING base_hash`

// deleteUnreferencedBodyStmt 删除不再被引用、也不是差分基准的正文行。删掉的是差分行时，
// 它的基准可能随之失去最后一个依赖，接着按同一条件尝试删除基准；基准自身不是差分，最多两轮。
func deleteUnreferencedBodyStmt(ctx context.Context, stmt *sql.Stmt, hash string) error {
	for hash != "" {
		var base string
		err := stmt.QueryRowContext(ctx, hash, hash, hash).Scan(&base)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		hash = base
	}
	return nil
}

func (s *Store) bodyCleanupFailure(ctx context.Context, batch int, err error) (bool, int64, error) {
	if isCleanupTimeout(ctx, err) && batch > 1 {
		s.bodyCleanupBatch = max(1, batch/2)
		return true, 0, nil
	}
	s.bodyCleanupSkipUntil = time.Now().Add(cleanupRetryInterval)
	s.bodyCleanupError = fmt.Errorf("清理过期正文失败（批量 %d，%s 内不再重试）: %w", batch, cleanupRetryInterval, err)
	return false, 0, s.bodyCleanupError
}
