package usageledger

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// ledgerRevision 标记账本已完成输入总量归一口径迁移。
// 旧库只有 upstream 原始四项 Token，input 是否含缓存因上游而异，直接相加会重复计数。
const ledgerRevision = 1

// normalizedInputTotalSQL 与 tokenusage.TotalInputTokens 同口径：
// 缓存读取大于 input 时 input 只是未缓存余量，三项求和；否则 input 已含缓存。
const normalizedInputTotalSQL = `CASE
	WHEN cache_read > input THEN input + cache_read + creation
	ELSE MAX(input, cache_read + creation)
END`

// bucketTotalSQL 是账本的总量口径：归一后的输入总量加输出。
// 不能再用 input + output + creation + cache_read，总量式上游的缓存读取会被重复计入。
const bucketTotalSQL = `input_total + output`

// migrate 给旧库补齐归一口径列，并按事实重算历史分桶。
// 必须在写循环启动前完成：加列与回填只做一次，之后 Open 只做列探测与版本读取。
func migrate(ctx context.Context, db *sql.DB) error {
	columns := []struct {
		table, name, declaration string
	}{
		{"usage_facts", "input_total", "INTEGER NOT NULL DEFAULT 0"},
		{"usage_buckets", "input_total", "INTEGER NOT NULL DEFAULT 0"},
		{"ledger_state", "revision", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, column := range columns {
		// 表名是固定常量，直接内联；pragma_table_info 只按名字查询列是否存在。
		var exists int
		query := fmt.Sprintf(`SELECT COUNT(*) FROM pragma_table_info('%s') WHERE name = ?`, column.table)
		if err := db.QueryRowContext(ctx, query, column.name).Scan(&exists); err != nil {
			return fmt.Errorf("读取用量账本表结构失败: %w", err)
		}
		if exists > 0 {
			continue
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE `+column.table+` ADD COLUMN `+column.name+` `+column.declaration); err != nil {
			return fmt.Errorf("升级用量账本列 %s.%s 失败: %w", column.table, column.name, err)
		}
	}
	var revision int64
	if err := db.QueryRowContext(ctx, `SELECT revision FROM ledger_state WHERE id = 1`).Scan(&revision); err != nil {
		return fmt.Errorf("读取用量账本版本失败: %w", err)
	}
	if revision >= ledgerRevision {
		return nil
	}
	if err := backfillInputTotal(ctx, db); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `UPDATE ledger_state SET revision = ? WHERE id = 1`, ledgerRevision); err != nil {
		return fmt.Errorf("写入用量账本版本失败: %w", err)
	}
	return nil
}

type bucketKey struct {
	day    string
	hour   int64
	model  string
	source string
}

type bucketSum struct {
	input, output, creation, cacheRead, inputTotal, attempts, updated int64
}

// backfillInputTotal 逐条归一事实后更新分桶。
// 分桶里原本混有“input 含缓存”和“input 只是余量”两种上游，只能从事实重建，
// 对聚合值再套公式仍有误差（基线库 109 桶中 70 桶混用，聚合近似偏差 0.53%）。
func backfillInputTotal(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "UsageLedger")
	if _, err := tx.ExecContext(ctx, `UPDATE usage_facts SET input_total = `+normalizedInputTotalSQL); err != nil {
		return fmt.Errorf("回填用量事实输入总量失败: %w", err)
	}
	if err := rebuildBuckets(ctx, tx); err != nil {
		return err
	}
	// 旧索引表达式按四项直接相加，重建为归一口径，供成长活跃时间查询命中。
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS usage_activity`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS usage_activity ON usage_facts(at_ms)
 WHERE source='upstream' AND input_total + output > 0`); err != nil {
		return err
	}
	return tx.Commit()
}

// rebuildBuckets 按事实重写每个分桶的合计列。
// attempts 与 updated 来自既有分桶（updated 是实际写入时刻，不能由事实时间反推），
// 事实中没有对应分桶时按事实时间补建。
func rebuildBuckets(ctx context.Context, tx *sql.Tx) error {
	var zoneName string
	if err := tx.QueryRowContext(ctx, `SELECT zone FROM ledger_state WHERE id = 1`).Scan(&zoneName); err != nil {
		return err
	}
	zone, err := loadZone(zoneName)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT at_ms, model, source, input, output, creation, cache_read, input_total FROM usage_facts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	sums := make(map[bucketKey]*bucketSum)
	for rows.Next() {
		var at int64
		var model, source string
		var sum bucketSum
		if err := rows.Scan(&at, &model, &source, &sum.input, &sum.output, &sum.creation, &sum.cacheRead, &sum.inputTotal); err != nil {
			return err
		}
		local := time.UnixMilli(at).In(zone)
		key := bucketKey{day: local.Format(dayFormat), hour: local.Truncate(time.Hour).UnixMilli(), model: model, source: source}
		entry := sums[key]
		if entry == nil {
			entry = &bucketSum{}
			sums[key] = entry
		}
		entry.input += sum.input
		entry.output += sum.output
		entry.creation += sum.creation
		entry.cacheRead += sum.cacheRead
		entry.inputTotal += sum.inputTotal
		entry.attempts++
		entry.updated = max(entry.updated, at)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	update, err := tx.PrepareContext(ctx, `UPDATE usage_buckets SET input = ?, output = ?, creation = ?, cache_read = ?, input_total = ?
WHERE day = ? AND hour_ms = ? AND model = ? AND source = ?`)
	if err != nil {
		return err
	}
	defer update.Close()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO usage_buckets(day, hour_ms, model, source, input, output, creation, cache_read, attempts, updated, input_total)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for key, sum := range sums {
		result, err := update.ExecContext(ctx, sum.input, sum.output, sum.creation, sum.cacheRead, sum.inputTotal,
			key.day, key.hour, key.model, key.source)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected > 0 {
			continue
		}
		if _, err := insert.ExecContext(ctx, key.day, key.hour, key.model, key.source,
			sum.input, sum.output, sum.creation, sum.cacheRead, sum.attempts, sum.updated, sum.inputTotal); err != nil {
			return err
		}
	}
	// 事实已按保留期清理、分桶仍在的旧库无法逐条重建；用同一判据对聚合值兜底，
	// 至少不会把 input_total 留成 0 而只统计输出。全零桶结果仍为 0。
	if _, err := tx.ExecContext(ctx, `UPDATE usage_buckets SET input_total = `+normalizedInputTotalSQL+`
WHERE input_total = 0 AND (input > 0 OR cache_read > 0 OR creation > 0)`); err != nil {
		return fmt.Errorf("回填历史分桶输入总量失败: %w", err)
	}
	return nil
}

// loadZone 复用账本统计时区；旧库 zone 为空时退回 UTC（与启用前的日界一致）。
func loadZone(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("加载用量账本时区失败: %w", err)
	}
	return zone, nil
}
