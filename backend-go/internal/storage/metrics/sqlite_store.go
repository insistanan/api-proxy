// 指标持久化：SQLite 缓冲写入、历史加载、清理与历史 Key 注册表。

package metrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// SQLiteStore SQLite 持久化存储
type SQLiteStore struct {
	db, readDB *sql.DB
	dbPath     string

	// 写入缓冲区
	writeBuffer    []PersistentRecord
	bufferMu       sync.Mutex
	pendingRecords int
	pendingBytes   int
	droppedRecords uint64
	lastWriteError string

	// 配置
	batchSize             int           // 批量写入阈值（记录数）
	flushInterval         time.Duration // 定时刷新间隔
	retentionDays         int           // 数据保留天数
	retentionDaysProvider func() int    // 可选热更新来源，构造后不修改函数本身
	cleanupInterval       func() time.Duration

	// 控制
	stopCh    chan struct{}
	wg        sync.WaitGroup
	closed    bool          // 是否已关闭
	flushMu   sync.Mutex    // 串行化 flush 与 delete 操作，避免并发竞态
	flushWake chan struct{} // 合并唤醒，由唯一写入循环刷盘
	flushErr  error
	closeOnce sync.Once
	closeErr  error
}

// SQLiteStoreConfig SQLite 存储配置
type SQLiteStoreConfig struct {
	DBPath                string // 数据库文件路径
	RetentionDays         int    // 数据保留天数（3-30）
	RetentionDaysProvider func() int
	CleanupInterval       func() time.Duration
}

// 硬编码的内部配置
const (
	defaultBatchSize     = 100              // 批量写入阈值
	defaultFlushInterval = 30 * time.Second // 定时刷新间隔
	maxPendingRecords    = 4096
	maxPendingBytes      = 8 << 20
	metricsWriteTimeout  = 5 * time.Second
)

// NewSQLiteStore 创建 SQLite 存储
func NewSQLiteStore(cfg *SQLiteStoreConfig) (*SQLiteStore, error) {
	if cfg == nil {
		cfg = &SQLiteStoreConfig{
			DBPath:        ".config/metrics.db",
			RetentionDays: 7,
		}
	}
	cleanupInterval := cfg.CleanupInterval
	if cleanupInterval == nil {
		cleanupInterval = func() time.Duration { return time.Hour }
	}

	// 验证保留天数范围
	if cfg.RetentionDays < 3 {
		cfg.RetentionDays = 3
	} else if cfg.RetentionDays > 30 {
		cfg.RetentionDays = 30
	}

	db, readDB, err := sqlitedb.OpenWithReadPool(cfg.DBPath, func(db *sql.DB) error {
		if err := initSchema(db); err != nil {
			return fmt.Errorf("初始化数据库 schema 失败: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	store := &SQLiteStore{
		readDB:                readDB,
		db:                    db,
		dbPath:                cfg.DBPath,
		writeBuffer:           make([]PersistentRecord, 0, defaultBatchSize),
		batchSize:             defaultBatchSize,
		flushInterval:         defaultFlushInterval,
		retentionDays:         cfg.RetentionDays,
		retentionDaysProvider: cfg.RetentionDaysProvider,
		cleanupInterval:       cleanupInterval,
		stopCh:                make(chan struct{}),
		flushWake:             make(chan struct{}, 1),
	}

	// 启动后台任务
	store.wg.Add(2)
	go store.flushLoop()
	go store.cleanupLoop()

	log.Printf("[SQLite-Init] 指标存储已初始化: %s (保留 %d 天)", cfg.DBPath, cfg.RetentionDays)
	return store, nil
}

// initSchema 初始化数据库表结构
func initSchema(db *sql.DB) error {
	schema := `
		-- 请求记录表
		CREATE TABLE IF NOT EXISTS request_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			metrics_key TEXT NOT NULL,
			base_url TEXT NOT NULL,
			key_mask TEXT NOT NULL,
			timestamp INTEGER NOT NULL,
			success INTEGER NOT NULL,
			skip_circuit INTEGER NOT NULL DEFAULT 0,
			input_tokens INTEGER DEFAULT 0,
			input_total_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER DEFAULT 0,
			cache_creation_tokens INTEGER DEFAULT 0,
			cache_read_tokens INTEGER DEFAULT 0,
			api_type TEXT NOT NULL DEFAULT 'messages',
			model TEXT NOT NULL DEFAULT ''
		);

		-- 索引：按 api_type 和时间查询
		CREATE INDEX IF NOT EXISTS idx_records_api_type_timestamp
			ON request_records(api_type, timestamp);

		CREATE INDEX IF NOT EXISTS idx_records_api_type_key_ts
			ON request_records(api_type, metrics_key, timestamp DESC, id DESC);

		-- 索引：按 metrics_key 查询
		CREATE INDEX IF NOT EXISTS idx_records_metrics_key
			ON request_records(metrics_key);

		-- 索引：按时间戳清理过期记录
		CREATE INDEX IF NOT EXISTS idx_records_timestamp
			ON request_records(timestamp);

		-- 历史 API Key 注册表：换 Key 后的旧 Key 用于统计聚合，属于运行时数据
		CREATE TABLE IF NOT EXISTS channel_historical_keys (
			api_type TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			api_key TEXT NOT NULL,
			added_at INTEGER NOT NULL,
			PRIMARY KEY (api_type, channel_id, api_key)
		);
	`

	_, err := db.Exec(schema)
	if err != nil {
		return err
	}

	// 只迁移确实缺失的列；锁冲突和损坏不能被当作“已经迁移”。
	for _, col := range []struct{ name, declaration string }{
		{"model", "TEXT NOT NULL DEFAULT ''"},
		{"input_total_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"skip_circuit", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if _, err := sqlitedb.EnsureColumn(context.Background(), db, "request_records", col.name, col.declaration); err != nil {
			return fmt.Errorf("迁移指标 %s 列失败: %w", col.name, err)
		}
	}
	return nil
}

// AddRecord 添加记录到写入缓冲区（非阻塞）
func (s *SQLiteStore) AddRecord(record PersistentRecord) {
	size := persistentRecordBytes(record)
	s.bufferMu.Lock()
	if s.closed {
		s.bufferMu.Unlock()
		return // 已关闭，忽略新记录
	}
	// 在途批次仍占用预算，失败回填不会突破总容量。
	if s.pendingRecords >= maxPendingRecords || size > maxPendingBytes-s.pendingBytes {
		s.droppedRecords++
		dropped := s.droppedRecords
		s.bufferMu.Unlock()
		if dropped == 1 || dropped&(dropped-1) == 0 {
			log.Printf("[SQLite-Queue] 指标队列容量不足，累计拒收 %d 条，持久统计存在缺口", dropped)
		}
		return
	}
	record.MetricsKey = strings.Clone(record.MetricsKey)
	record.BaseURL = strings.Clone(record.BaseURL)
	record.KeyMask = strings.Clone(record.KeyMask)
	record.Model = strings.Clone(record.Model)
	record.APIType = strings.Clone(record.APIType)
	s.writeBuffer = append(s.writeBuffer, record)
	s.pendingRecords++
	s.pendingBytes += size
	shouldFlush := len(s.writeBuffer) >= s.batchSize
	s.bufferMu.Unlock()

	if shouldFlush {
		select {
		case s.flushWake <- struct{}{}:
		default:
		}
	}
}

// flush 刷新缓冲区到数据库
func (s *SQLiteStore) flush() error {
	s.bufferMu.Lock()
	if len(s.writeBuffer) == 0 {
		s.bufferMu.Unlock()
		return nil
	}

	// 取出缓冲区数据
	records := s.writeBuffer
	s.writeBuffer = make([]PersistentRecord, 0, s.batchSize)
	s.bufferMu.Unlock()

	// 批量写入
	err := s.batchInsertRecords(records)
	s.bufferMu.Lock()
	defer s.bufferMu.Unlock()
	if err != nil {
		log.Printf("[SQLite-Flush] 警告: 批量写入指标记录失败: %v", err)
		s.lastWriteError = err.Error()
		s.writeBuffer = append(records, s.writeBuffer...)
		return fmt.Errorf("%d 条指标未能落盘: %w", len(records), err)
	}
	s.lastWriteError = ""
	s.pendingRecords -= len(records)
	for _, record := range records {
		s.pendingBytes -= persistentRecordBytes(record)
	}
	return nil
}

// batchInsertRecords 批量插入记录
func (s *SQLiteStore) batchInsertRecords(records []PersistentRecord) error {
	if len(records) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), metricsWriteTimeout)
	defer cancel()
	return sqlitedb.WithWriteTx(ctx, s.db, "Metrics", func(tx *sql.Tx) error {

		stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO request_records
		(metrics_key, base_url, key_mask, timestamp, success,
		 input_tokens, input_total_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, api_type, model, skip_circuit)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		for _, r := range records {
			success := 0
			if r.Success {
				success = 1
			}
			_, err := stmt.ExecContext(ctx,
				r.MetricsKey, r.BaseURL, r.KeyMask, r.Timestamp.Unix(), success,
				r.InputTokens, r.InputTotalTokens, r.OutputTokens, r.CacheCreationTokens, r.CacheReadTokens, r.APIType, r.Model, r.SkipCircuit,
			)
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// CleanupOldRecords 清理过期数据（分批删除，避免大批量清理长时间占锁）
func (s *SQLiteStore) CleanupOldRecords(before time.Time) (int64, error) {
	const cleanupBatch = 10000
	cutoff := before.Unix()
	var total int64
	for {
		ctx, cancel := context.WithTimeout(context.Background(), metricsWriteTimeout)
		result, err := s.db.ExecContext(ctx,
			"DELETE FROM request_records WHERE id IN (SELECT id FROM request_records WHERE timestamp < ? LIMIT ?)",
			cutoff, cleanupBatch,
		)
		cancel()
		if err != nil {
			return total, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += affected
		if affected < cleanupBatch {
			return total, nil
		}
	}
}

// DeleteRecordsByMetricsKeys 按 metrics_key 和 api_type 批量删除记录
// apiType: 接口类型（messages/responses/gemini/chat），避免误删其他接口的数据
func (s *SQLiteStore) DeleteRecordsByMetricsKeys(metricsKeys []string, apiType string) (int64, error) {
	if len(metricsKeys) == 0 {
		return 0, nil
	}

	// 获取 flush 锁，确保删除期间不会有后台 flush 写入新记录
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	// 先刷新缓冲区，确保待删除的记录已写入数据库
	if err := s.flush(); err != nil {
		return 0, fmt.Errorf("删除前保存指标失败，未执行删除: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), metricsWriteTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer sqlitedb.Rollback(tx, "Metrics")

	// 分批删除，限制单条 SQL 的参数数量。
	const batchSize = 500
	var totalDeleted int64

	for i := 0; i < len(metricsKeys); i += batchSize {
		end := i + batchSize
		if end > len(metricsKeys) {
			end = len(metricsKeys)
		}
		batch := metricsKeys[i:end]

		args := make([]interface{}, 0, len(batch)+1)
		args = append(args, apiType)
		for _, key := range batch {
			args = append(args, key)
		}

		query := fmt.Sprintf(
			"DELETE FROM request_records WHERE api_type = ? AND metrics_key IN (%s)",
			sqlitedb.InPlaceholders(len(batch)),
		)

		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("删除指标批次 %d-%d 失败: %w", i, end, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		totalDeleted += affected
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return totalDeleted, nil
}

// flushLoop 定时刷新循环
func (s *SQLiteStore) flushLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()

	for {
		stopping := false
		select {
		case <-ticker.C:
		case <-s.flushWake:
		case <-s.stopCh:
			stopping = true
		}
		s.flushMu.Lock()
		err := s.flush()
		s.flushMu.Unlock()
		if stopping {
			s.flushErr = err
			return
		}
		if err != nil {
			// 写入失败后限速；持续请求只能合并一个唤醒，不能形成磁盘重试风暴。
			retry := time.NewTimer(time.Second)
			select {
			case <-retry.C:
			case <-s.stopCh:
				retry.Stop()
				s.flushMu.Lock()
				s.flushErr = s.flush()
				s.flushMu.Unlock()
				return
			}
		}
	}
}

// cleanupLoop 定期清理循环
func (s *SQLiteStore) cleanupLoop() {
	defer s.wg.Done()

	// 启动时先清理一次
	s.doCleanup()

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	lastCleanup := time.Now()

	for {
		select {
		case now := <-ticker.C:
			if now.Sub(lastCleanup) < s.cleanupInterval() {
				continue
			}
			s.doCleanup()
			lastCleanup = now
		case <-s.stopCh:
			return
		}
	}
}

// doCleanup 执行清理
func (s *SQLiteStore) doCleanup() {
	retentionDays := s.retentionDays
	if s.retentionDaysProvider != nil {
		retentionDays = s.retentionDaysProvider()
	}
	if retentionDays < 3 || retentionDays > 30 {
		log.Printf("[SQLite-Cleanup] 指标保留期无效: %d，取消本次清理", retentionDays)
		return
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	deleted, err := s.CleanupOldRecords(cutoff)
	if err != nil {
		log.Printf("[SQLite-Cleanup] 警告: 清理过期指标记录失败: %v", err)
	} else if deleted > 0 {
		log.Printf("[SQLite-Cleanup] 已清理 %d 条过期指标记录（超过 %d 天）", deleted, retentionDays)
	}
}

// Close 关闭存储
func (s *SQLiteStore) Close() error {
	s.closeOnce.Do(func() {
		// 标记为已关闭，阻止新记录
		s.bufferMu.Lock()
		s.closed = true
		s.bufferMu.Unlock()

		// 停止后台循环（flushLoop 会在退出前执行最后一次 flush）
		close(s.stopCh)
		s.wg.Wait()

		s.closeErr = errors.Join(s.flushErr, sqlitedb.ClosePools(s.db, s.readDB))
	})
	return s.closeErr
}

// QueueStatus 区分已接受待写数据与容量拒收，统计缺口不能显示成完整成功。
type QueueStatus struct {
	PendingRecords int    `json:"pendingRecords"`
	PendingBytes   int    `json:"pendingBytes"`
	DroppedRecords uint64 `json:"droppedRecords"`
	LastError      string `json:"lastError,omitempty"`
}

func (s *SQLiteStore) QueueStatus() QueueStatus {
	s.bufferMu.Lock()
	defer s.bufferMu.Unlock()
	return QueueStatus{s.pendingRecords, s.pendingBytes, s.droppedRecords, s.lastWriteError}
}

func persistentRecordBytes(record PersistentRecord) int {
	// 包含结构体、切片槽及分配开销，避免只计字符串而低估待写内存。
	return 256 + len(record.MetricsKey) + len(record.BaseURL) + len(record.KeyMask) + len(record.Model) + len(record.APIType)
}

func (s *SQLiteStore) loadKeyHistory(since time.Time, apiType string) (map[string]*KeyMetrics, error) {
	ctx := context.Background()
	keys := make(map[string]*KeyMetrics)
	return sqlitedb.ReadSnapshot(ctx, s.readDB, "Metrics", keys, func(tx *sql.Tx) (map[string]*KeyMetrics, error) {
		if err := loadKeyAggregates(tx, since.Unix(), apiType, keys); err != nil {
			return nil, fmt.Errorf("读取指标汇总失败: %w", err)
		}
		if len(keys) > 0 {
			if err := visitRecentRecordsPerKey(tx, since.Unix(), apiType, keys); err != nil {
				return nil, fmt.Errorf("读取近期指标失败: %w", err)
			}
		}
		return keys, nil
	})
}

func loadKeyAggregates(tx *sql.Tx, since int64, apiType string, keys map[string]*KeyMetrics) error {
	rows, err := tx.Query(`SELECT metrics_key, COUNT(*), COUNT(*) FILTER (WHERE success = 1),
		MAX(timestamp) FILTER (WHERE success = 1), MAX(timestamp) FILTER (WHERE success != 1)
		FROM request_records WHERE api_type = ? AND timestamp >= ? GROUP BY metrics_key`, apiType, since)
	if err != nil {
		return err
	}
	return sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		key := &KeyMetrics{}
		var success, failure sql.NullInt64
		if err := row.Scan(&key.MetricsKey, &key.RequestCount, &key.SuccessCount, &success, &failure); err != nil {
			return err
		}
		key.FailureCount = key.RequestCount - key.SuccessCount
		if success.Valid {
			t := time.Unix(success.Int64, 0)
			key.LastSuccessAt = &t
		}
		if failure.Valid {
			t := time.Unix(failure.Int64, 0)
			key.LastFailureAt = &t
		}
		key.requestHistory = make([]RequestRecord, 0, min(key.RequestCount, maxRequestHistoryPerKey))
		keys[key.MetricsKey] = key
		return nil
	})
}

func visitRecentRecordsPerKey(tx *sql.Tx, since int64, apiType string, keys map[string]*KeyMetrics) error {
	// 窗口只排名索引中的 ID，裁剪后再取明细。秒级时间戳相同时按写入顺序取尾部。
	rows, err := tx.Query(`WITH ranked AS (
		SELECT id, ROW_NUMBER() OVER (PARTITION BY metrics_key ORDER BY timestamp DESC, id DESC) AS position
		FROM request_records WHERE api_type = ? AND timestamp >= ?
	)
	SELECT r.metrics_key, r.base_url, r.key_mask, r.timestamp, r.success, r.input_tokens,
	       r.input_total_tokens, r.output_tokens, r.cache_creation_tokens, r.cache_read_tokens, r.model, r.skip_circuit
	FROM ranked JOIN request_records r ON r.id = ranked.id
	WHERE ranked.position <= ? ORDER BY r.metrics_key, r.timestamp, r.id`, apiType, since, maxRequestHistoryPerKey)
	if err != nil {
		return err
	}
	return sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var id, url, mask string
		var stamp int64
		var success int
		var record RequestRecord
		if err := row.Scan(&id, &url, &mask, &stamp, &success, &record.InputTokens, &record.InputTotalTokens,
			&record.OutputTokens, &record.CacheCreationInputTokens, &record.CacheReadInputTokens, &record.Model, &record.SkipCircuit); err != nil {
			return err
		}
		record.Timestamp, record.Success = time.Unix(stamp, 0), success == 1
		key := keys[id]
		key.BaseURL, key.KeyMask = url, mask
		key.requestHistory = append(key.requestHistory, record)
		return nil
	})
}

// 历史 API Key 注册表：换 Key 后仍需用旧 Key 聚合统计。
// 稳态跟随指标库保存；配置层只在待同步提交中暂存完整快照，以便失败恢复。
// 渠道身份使用稳定 ID，避免渠道重排或索引变化后错绑。

// SaveHistoricalKeys 覆盖保存某渠道的历史 Key 集合。
func (s *SQLiteStore) SaveHistoricalKeys(apiType string, channelID string, keys []string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("保存历史 Key 失败: 指标库未初始化")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启历史 Key 事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Metrics")

	if _, err := tx.Exec(
		`DELETE FROM channel_historical_keys WHERE api_type = ? AND channel_id = ?`,
		apiType, channelID,
	); err != nil {
		return fmt.Errorf("清理历史 Key 失败: %w", err)
	}

	now := time.Now().UnixMilli()
	for _, key := range keys {
		if key == "" {
			continue
		}
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO channel_historical_keys (api_type, channel_id, api_key, added_at) VALUES (?, ?, ?, ?)`,
			apiType, channelID, key, now,
		); err != nil {
			return fmt.Errorf("写入历史 Key 失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交历史 Key 失败: %w", err)
	}
	return nil
}

// LoadHistoricalKeys 按渠道 ID 读取某协议下的历史 Key。
func (s *SQLiteStore) LoadHistoricalKeys(apiType string) (map[string][]string, error) {
	result := make(map[string][]string)
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("读取历史 Key 失败: 指标库未初始化")
	}
	rows, err := s.readDB.Query(
		`SELECT channel_id, api_key FROM channel_historical_keys WHERE api_type = ? ORDER BY added_at, rowid`,
		apiType,
	)
	if err != nil {
		return nil, fmt.Errorf("读取历史 Key 失败: %w", err)
	}
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var channelID, apiKey string
		if err := row.Scan(&channelID, &apiKey); err != nil {
			return fmt.Errorf("解析历史 Key 失败: %w", err)
		}
		result[channelID] = append(result[channelID], apiKey)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("遍历历史 Key 失败: %w", err)
	}
	return result, nil
}

// DeleteHistoricalKeys 删除某渠道的历史 Key。
func (s *SQLiteStore) DeleteHistoricalKeys(apiType string, channelID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("删除历史 Key 失败: 指标库未初始化")
	}
	if _, err := s.db.Exec(
		`DELETE FROM channel_historical_keys WHERE api_type = ? AND channel_id = ?`,
		apiType, channelID,
	); err != nil {
		return fmt.Errorf("删除历史 Key 失败: %w", err)
	}
	return nil
}
