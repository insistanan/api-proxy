package logger

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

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
