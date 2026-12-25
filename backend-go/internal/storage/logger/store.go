// 日志存储核心：Store 生命周期、写入队列与批量落库循环。

package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type writeKind int

const (
	writeApp writeKind = iota
	writeTraffic
	writeRequest
	writeFlush
)

const (
	maxQueuedLogBytes    = 16 << 20
	maxWriteBatchBytes   = 2 << 20
	maxWriteBatchEntries = 256
	logWriteTimeout      = 5 * time.Second
	logEnqueueTimeout    = 250 * time.Millisecond
	cleanupBatchSize     = 1000
	// 自动清理和日志写入共用一条连接。单批预算到点就中断，避免大正文把写入堵住。
	cleanupTimeout = 1 * time.Second
	// 流量和请求日志带正文。一次删一千行很容易超预算，超时还会把 WAL 里这笔删除整批回滚。
	cleanupShrinkBatch = 32
	// 某张表报错或单行仍超时后暂停清理这么久，避免每分钟重复扫描同一张大表。
	cleanupRetryInterval = time.Hour
)

type queuedWrite struct {
	kind      writeKind
	app       AppLog
	traffic   TrafficLog
	request   RequestLogRecord
	flushDone chan error
	bytes     int
}

// Store 是 logs.db 的唯一写入口。服务进程持有一份；CLI 只读打开。
type Store struct {
	db              *sql.DB
	readDB          *sql.DB
	dbPath          string
	bootID          string
	mu              sync.Mutex
	queue           chan queuedWrite
	done            chan struct{}
	compactRequest  chan struct{}
	closeOnce       sync.Once
	wg              sync.WaitGroup
	readOnly        bool
	bodyRefs        bool
	bodyParts       bool
	autoVacuum      int
	requestIndex    bool
	toolIndex       bool
	bodyStates      bool
	policyProvider  func() StoragePolicy
	cleanupInterval func() time.Duration
	statusMu        sync.Mutex
	maintenance     MaintenanceStatus
	budgetPaused    bool
	budgetEvents    []BudgetEvent
	closeErr        error

	queueMu        sync.Mutex
	queueBytes     int
	spaceReady     chan struct{}
	flushWaiters   map[chan error]struct{}
	closed         bool
	writeErr       error
	queueStatus    QueueStatus
	diagnosticMu   sync.Mutex
	lastDiagnostic time.Time

	// cleanupBatch / cleanupCeiling 按 app、traffic、request、body 记住删得动的批量。
	// ceiling 是上次超时的批量，本进程内不再涨回去；cleanupSkipUntil 表示该表暂停清理到什么时候。
	// 只在持有 s.mu 时访问。
	cleanupBatch         [4]int
	cleanupCeiling       [4]int
	cleanupSkipUntil     [4]time.Time
	cleanupErrors        [4]error
	bodyCleanupBatch     int
	bodyCleanupSkipUntil time.Time
	bodyCleanupError     error
	// 回收超时后只缩批；回收与 checkpoint 的错误、退避分别保存，均由 s.mu 保护。
	vacuumBatch         int
	vacuumSkipUntil     time.Time
	vacuumError         error
	checkpointSkipUntil time.Time
	checkpointError     error

	// 短期缓存刚落库的 client_request 原文（按条数与字节预算 LRU 管理，空闲 15 秒自动清空），
	// 让紧随其后的 upstream_request 差分（含同请求多轮重试/故障转移）直接命中内存，避免刚压完立刻从 SQLite 读出解压。
	// 只在持有 s.mu 时访问。
	deltaBases     []cachedDeltaBase
	deltaBaseBytes int
}

func initLogSchema(db *sql.DB) error {
	if err := createLogSchema(db); err != nil {
		return err
	}
	if err := migrateBodyStorage(db); err != nil {
		return err
	}
	return initRequestIndex(db)
}

// createLogSchema 只建表、索引与触发器；清理全部后的重建复用同一份定义。
func createLogSchema(db *sql.DB) error {
	for _, statement := range logSchemaStatements() {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("初始化日志表失败: %w", err)
		}
	}
	return nil
}

func logSchemaStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS app_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			unix_milli INTEGER NOT NULL,
			timestamp TEXT NOT NULL,
			tag TEXT NOT NULL DEFAULT '',
			message TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_app_logs_unix ON app_logs(unix_milli, id)`,
		`CREATE TABLE IF NOT EXISTS traffic_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			unix_milli INTEGER NOT NULL,
			timestamp TEXT NOT NULL,
			request_id TEXT NOT NULL,
			attempt_id TEXT NOT NULL DEFAULT '',
			phase TEXT NOT NULL,
			api_type TEXT NOT NULL DEFAULT '',
			method TEXT NOT NULL DEFAULT '',
			url TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			stream INTEGER NOT NULL DEFAULT 0,
			headers_json TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			truncated INTEGER NOT NULL DEFAULT 0,
			original_bytes INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_logs_unix ON traffic_logs(unix_milli, id)`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_logs_request ON traffic_logs(request_id, unix_milli, id)`,
		`CREATE TABLE IF NOT EXISTS traffic_bodies (body_hash TEXT PRIMARY KEY, body BLOB NOT NULL, created_at INTEGER NOT NULL,
			base_hash TEXT NOT NULL DEFAULT '', prefix_runes INTEGER NOT NULL DEFAULT 0, suffix_runes INTEGER NOT NULL DEFAULT 0,
			encoding TEXT NOT NULL DEFAULT '')`,
		// 清理按 created_at 找过期正文；覆盖索引让判断不必读取大正文所在的整行。
		`CREATE INDEX IF NOT EXISTS idx_traffic_bodies_created ON traffic_bodies(created_at, body_hash)`,
		`CREATE TABLE IF NOT EXISTS traffic_body_refs (traffic_id INTEGER PRIMARY KEY, body_hash TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_body_refs_hash ON traffic_body_refs(body_hash)`,
		`CREATE TABLE IF NOT EXISTS traffic_body_state (traffic_id INTEGER PRIMARY KEY, unix_milli INTEGER NOT NULL, state TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_body_expiry ON traffic_body_state(state, unix_milli, traffic_id)`,
		// 旧正文只补采集状态，不解析或复制正文；过期查询随后走状态覆盖索引。
		`INSERT INTO traffic_body_state (traffic_id, unix_milli, state)
			SELECT id, unix_milli, CASE WHEN truncated = 1 THEN 'truncated' ELSE 'stored' END FROM traffic_logs
			WHERE phase IN ('client_request', 'client_input', 'upstream_request', 'upstream_response', 'stream_synth')
			AND id > COALESCE((SELECT MAX(traffic_id) FROM traffic_body_state), 0)`,
		`CREATE TRIGGER IF NOT EXISTS delete_traffic_body_state AFTER DELETE ON traffic_logs
			BEGIN DELETE FROM traffic_body_state WHERE traffic_id = OLD.id; END`,
		`CREATE TRIGGER IF NOT EXISTS delete_traffic_body_ref AFTER DELETE ON traffic_logs
			BEGIN DELETE FROM traffic_body_refs WHERE traffic_id = OLD.id; END`,
		`CREATE TABLE IF NOT EXISTS request_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			unix_milli INTEGER NOT NULL,
			timestamp TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			api_type TEXT NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_request_logs_unix ON request_logs(unix_milli, id)`,
		`CREATE INDEX IF NOT EXISTS idx_request_logs_api ON request_logs(api_type, unix_milli, id)`,
		`CREATE INDEX IF NOT EXISTS idx_request_logs_request ON request_logs(request_id, unix_milli, id)`,
		`CREATE TABLE IF NOT EXISTS log_tool_observations (
			traffic_id INTEGER NOT NULL, ordinal INTEGER NOT NULL, request_id TEXT NOT NULL,
			call_id TEXT NOT NULL, payload_json TEXT NOT NULL, PRIMARY KEY(traffic_id, ordinal)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_log_tools_call ON log_tool_observations(call_id, request_id)`,
		`CREATE INDEX IF NOT EXISTS idx_log_tools_request ON log_tool_observations(request_id, call_id)`,
		`CREATE TRIGGER IF NOT EXISTS delete_log_tools AFTER DELETE ON traffic_logs
			BEGIN DELETE FROM log_tool_observations WHERE traffic_id = OLD.id; END`,
		`CREATE TABLE IF NOT EXISTS availability_samples (
			request_log_id INTEGER PRIMARY KEY,
			unix_milli INTEGER NOT NULL,
			kind TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			model TEXT NOT NULL,
			candidate_id TEXT NOT NULL,
			outcome TEXT NOT NULL,
			reason TEXT NOT NULL,
			cooldown_until INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_availability_window ON availability_samples(kind, unix_milli)`,
		`CREATE INDEX IF NOT EXISTS idx_availability_kind_channel_time ON availability_samples(kind, channel_id, unix_milli)`,
		`CREATE TRIGGER IF NOT EXISTS delete_availability_sample AFTER DELETE ON request_logs
			BEGIN DELETE FROM availability_samples WHERE request_log_id = OLD.id; END`,
	}
}

// migrateBodyStorage 给旧库补齐差分层列并回填正文编码，再按需建索引。
// 新库由上面的 CREATE TABLE 直接建全列，这里全部 no-op。
func migrateBodyStorage(db *sql.DB) error {
	columns := []struct {
		name        string
		declaration string
	}{
		{"base_hash", "TEXT NOT NULL DEFAULT ''"},
		{"prefix_runes", "INTEGER NOT NULL DEFAULT 0"},
		{"suffix_runes", "INTEGER NOT NULL DEFAULT 0"},
		{"encoding", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, column := range columns {
		if _, err := sqlitedb.EnsureColumn(context.Background(), db, "traffic_bodies", column.name, column.declaration); err != nil {
			return fmt.Errorf("升级日志正文表列 %s 失败: %w", column.name, err)
		}
	}
	statements := []string{
		// 新建的差分层索引；旧库在建列后同样适用。
		`CREATE INDEX IF NOT EXISTS idx_traffic_bodies_base ON traffic_bodies(base_hash)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("升级日志正文存储失败: %w", err)
		}
	}
	return nil
}

// Open 打开可写日志库并启动后台写入 / 清理。
func Open(path string) (*Store, error) {
	return openWithPolicy(path, nil, nil)
}

func openWithPolicy(path string, provider func() StoragePolicy, interval func() time.Duration) (*Store, error) {
	if interval == nil {
		interval = func() time.Duration { return time.Minute }
	}
	if provider != nil {
		if err := validateStoragePolicy(provider()); err != nil {
			return nil, err
		}
	}
	path = strings.TrimSpace(path)
	newFile := false
	if path != ":memory:" {
		_, err := os.Stat(path)
		newFile = os.IsNotExist(err)
		if err != nil && !newFile {
			return nil, fmt.Errorf("访问日志数据库失败: %w", err)
		}
	}
	// 大正文写入保留 4 MiB 页缓存。仅在新文件建表前启用增量回收，不改变旧库模式。
	db, readDB, err := sqlitedb.OpenWithReadPool(path, func(db *sql.DB) error {
		ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
		defer cancel()
		if _, err := db.ExecContext(ctx, `PRAGMA cache_size = -4096`); err != nil {
			return fmt.Errorf("设置日志写入缓存失败: %w", err)
		}
		if newFile {
			if _, err := db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL`); err != nil {
				return fmt.Errorf("设置日志增量回收失败: %w", err)
			}
		}
		return initLogSchema(db)
	})
	if err != nil {
		return nil, err
	}
	store := &Store{
		db:              db,
		readDB:          readDB,
		dbPath:          path,
		bootID:          NewRequestID(),
		bodyRefs:        true,
		bodyParts:       true,
		requestIndex:    true,
		toolIndex:       true,
		bodyStates:      true,
		policyProvider:  provider,
		cleanupInterval: interval,
		queue:           make(chan queuedWrite, writeQueueSize),
		done:            make(chan struct{}),
		compactRequest:  make(chan struct{}, 1),
		spaceReady:      make(chan struct{}),
		flushWaiters:    make(map[chan error]struct{}),
	}
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&store.autoVacuum); err != nil {
		return nil, errors.Join(fmt.Errorf("读取日志库回收模式失败: %w", err), sqlitedb.ClosePools(db, readDB))
	}
	store.wg.Add(3)
	go store.writeLoop()
	go store.cleanupLoop()
	go store.compactionLoop()
	return store, nil
}

// OpenReadOnly 供 CLI 查询。不启动写入循环。
func OpenReadOnly(path string) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		path = DefaultDBPath
	}
	if path == ":memory:" {
		return nil, fmt.Errorf("内存日志数据库不能通过路径重新只读打开")
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("日志数据库不存在: %s（服务启动后才会创建）", path)
		}
		return nil, fmt.Errorf("访问日志数据库失败: %w", err)
	}
	db, err := sqlitedb.OpenReadPool(path, nil)
	if err != nil {
		return nil, err
	}
	store := &Store{
		readDB:   db,
		dbPath:   path,
		readOnly: true,
	}
	tables := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('traffic_body_refs','log_request_index','log_tool_observations','traffic_body_state')`)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("读取日志数据库结构失败: %w", err), db.Close())
	}
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var name string
		if err := row.Scan(&name); err != nil {
			return err
		}
		tables[name] = true
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("读取日志数据库结构失败: %w", err), db.Close())
	}
	store.bodyRefs = tables["traffic_body_refs"]
	// 旧库可能没有 base_hash 等差分层列；只有材料齐备时才按差分读取。
	store.bodyParts = false
	if store.bodyRefs {
		var partColumns int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('traffic_bodies')
			WHERE name IN ('base_hash', 'prefix_runes', 'suffix_runes', 'encoding')`).Scan(&partColumns); err != nil {
			return nil, errors.Join(fmt.Errorf("读取日志正文差分结构失败: %w", err), db.Close())
		}
		store.bodyParts = partColumns == 4
	}
	store.requestIndex = tables["log_request_index"]
	store.toolIndex = store.requestIndex && tables["log_tool_observations"]
	store.bodyStates = tables["traffic_body_state"]
	return store, nil
}

// BootID 用于识别上次进程遗留且没有收尾的请求。
func (s *Store) BootID() string {
	if s == nil {
		return ""
	}
	return s.bootID
}

func queuedWriteBytes(item queuedWrite) int {
	return 512 + len(item.app.Timestamp) + len(item.app.Tag) + len(item.app.Message) +
		len(item.traffic.Timestamp) + len(item.traffic.RequestID) + len(item.traffic.AttemptID) +
		len(item.traffic.Phase) + len(item.traffic.APIType) + len(item.traffic.Method) +
		len(item.traffic.URL) + len(item.traffic.HeadersJSON) + len(item.traffic.Body) + len(item.traffic.toolObservations)*2048 +
		len(item.request.Timestamp) + len(item.request.RequestID) + len(item.request.APIType) + len(item.request.Payload)
}

func (s *Store) record(item queuedWrite) error {
	err := s.enqueue(item)
	if err != nil {
		s.reportError(err)
	}
	return err
}

func (s *Store) RecordTraffic(entry TrafficLog) error {
	entry = applyCapture(entry)
	entry = normalizeTrafficLog(entry)
	// 索引依赖生命周期 JSON；非法输入在入队前拒绝，避免永久重试阻塞后续日志。
	if _, err := parseTrafficLifecycle(entry.Phase, entry.Body); err != nil {
		s.reportError(err)
		return err
	}
	return s.record(queuedWrite{kind: writeTraffic, traffic: entry})
}

func (s *Store) RecordRequest(entry RequestLogRecord) error {
	entry = normalizeRequestRecord(entry)
	entry.Payload = append([]byte(nil), entry.Payload...)
	if entry.Availability != nil {
		sample := *entry.Availability
		entry.Availability = &sample
	}
	if _, err := parseRequestLogMeta(entry.Payload); err != nil {
		s.reportError(err)
		return err
	}
	return s.record(queuedWrite{kind: writeRequest, request: entry})
}

// Flush 等待此前接收的日志提交，并返回异步写入的实际错误。
func (s *Store) Flush() error {
	ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
	defer cancel()
	return s.FlushContext(ctx)
}

// FlushContext 只等待此前已接收的记录；取消等待不会撤回已入队的日志。
func (s *Store) FlushContext(ctx context.Context) error {
	if s != nil && s.readOnly {
		return nil
	}
	done := make(chan error, 1)
	if err := s.enqueueContext(ctx, queuedWrite{kind: writeFlush, flushDone: done}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.queueMu.Lock()
		delete(s.flushWaiters, done)
		s.queueMu.Unlock()
		return fmt.Errorf("等待日志落库中断，已接收记录仍会继续写入: %w", ctx.Err())
	}
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		defaultStore.CompareAndSwap(s, nil)
		s.queueMu.Lock()
		s.closed = true
		if !s.readOnly {
			close(s.done)
			s.notifySpaceLocked()
		}
		s.queueMu.Unlock()
		if !s.readOnly {
			s.wg.Wait()
		}
		s.queueMu.Lock()
		s.closeErr = s.writeErr
		s.queueMu.Unlock()
		s.closeErr = errors.Join(s.closeErr, sqlitedb.ClosePools(s.db, s.readDB))
	})
	return s.closeErr
}

func (s *Store) completeBatch(batch []queuedWrite, err error) {
	s.queueMu.Lock()
	for i := range batch {
		s.queueBytes -= batch[i].bytes
		if batch[i].kind != writeFlush {
			s.queueStatus.PendingEntries--
		}
		if batch[i].flushDone != nil {
			if _, waiting := s.flushWaiters[batch[i].flushDone]; waiting {
				batch[i].flushDone <- err
				delete(s.flushWaiters, batch[i].flushDone)
			}
		}
		batch[i] = queuedWrite{}
	}
	s.notifySpaceLocked()
	s.queueMu.Unlock()
}

// enqueue 对条数和字节数同时施加背压；拥堵超过预算后明确拒绝新记录并计数。
// 已接收的日志仍保留并重试，避免日志拥堵无限阻塞请求转发。
func (s *Store) enqueue(item queuedWrite) error {
	ctx, cancel := context.WithTimeout(context.Background(), logEnqueueTimeout)
	defer cancel()
	return s.enqueueContext(ctx, item)
}

func (s *Store) enqueueContext(ctx context.Context, item queuedWrite) (err error) {
	if s == nil || s.readOnly {
		return fmt.Errorf("日志存储不可写")
	}
	defer func() {
		if err != nil && item.kind != writeFlush {
			s.queueMu.Lock()
			s.queueStatus.RejectedWrites++
			s.queueStatus.LastRejectedAt = time.Now().UTC().Format(time.RFC3339Nano)
			s.queueStatus.LastRejectedError = err.Error()
			s.queueMu.Unlock()
		}
	}()
	item.bytes = queuedWriteBytes(item)
	if item.bytes > maxQueuedLogBytes {
		return fmt.Errorf("单条日志超过 %d MiB 缓冲上限", maxQueuedLogBytes>>20)
	}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("日志入队等待中断，当前记录未接收: %w", err)
		}
		s.queueMu.Lock()
		if s.closed {
			s.queueMu.Unlock()
			return fmt.Errorf("日志存储已关闭")
		}
		if err := s.writeErr; err != nil {
			s.queueMu.Unlock()
			return fmt.Errorf("日志存储故障，当前入队项未接收；已接收记录仍会重试: %w", err)
		}
		if len(s.queue) < cap(s.queue) && s.queueStatus.PendingEntries < cap(s.queue) && s.queueBytes+item.bytes <= maxQueuedLogBytes {
			s.queueBytes += item.bytes
			if item.kind != writeFlush {
				s.queueStatus.AcceptedWrites++
				s.queueStatus.PendingEntries++
			}
			if item.flushDone != nil {
				s.flushWaiters[item.flushDone] = struct{}{}
			}
			s.queue <- item
			s.queueMu.Unlock()
			return nil
		}
		ready := s.spaceReady
		s.queueMu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
			return fmt.Errorf("日志队列拥堵，当前记录未接收: %w", ctx.Err())
		}
	}
}

func (s *Store) writeLoop() {
	defer s.wg.Done()
	defer s.clearDeltaBases()
	batch := make([]queuedWrite, 0, maxWriteBatchEntries)
	idleTimer := time.NewTimer(deltaBaseIdleTTL)
	idleTimer.Stop()
	defer idleTimer.Stop()
	timerArmed := false
	for {
		var first queuedWrite
		// 非阻塞快取下一条记录，高吞吐时避免反复重置定时器与获取 deltaBases 锁。
		select {
		case first = <-s.queue:
		default:
			if s.hasDeltaBases() {
				if !timerArmed {
					idleTimer.Reset(deltaBaseIdleTTL)
					timerArmed = true
				}
				select {
				case first = <-s.queue:
					idleTimer.Stop()
					timerArmed = false
				case <-idleTimer.C:
					timerArmed = false
					s.clearDeltaBases()
					continue
				case <-s.done:
					idleTimer.Stop()
					timerArmed = false
					select {
					case first = <-s.queue:
					default:
						return
					}
				}
			} else {
				select {
				case first = <-s.queue:
				case <-s.done:
					select {
					case first = <-s.queue:
					default:
						return
					}
				}
			}
		}
		batch = append(batch[:0], first)
		batchBytes := first.bytes
	collect:
		for len(batch) < maxWriteBatchEntries && batchBytes < maxWriteBatchBytes && batch[len(batch)-1].kind != writeFlush {
			select {
			case item := <-s.queue:
				batch = append(batch, item)
				batchBytes += item.bytes
			default:
				break collect
			}
		}
		err := s.writeBatchWithRetry(batch)
		s.completeBatch(batch, err)
		// 重试和通知已结束，清除复用数组，避免空闲写入循环保留旧正文。
		clear(batch)
		batch = batch[:0]
		if err != nil {
			// 只有关闭期间仍无法落库才结束重试；Close 返回错误并释放内存。
			for {
				select {
				case item := <-s.queue:
					s.completeBatch([]queuedWrite{item}, err)
				default:
					return
				}
			}
		}
	}
}

func (s *Store) writeBatchWithRetry(batch []queuedWrite) error {
	// 只在后台解析一次，避开请求协程以及 SQLite 写锁和事务。
	for i := range batch {
		if batch[i].kind == writeTraffic {
			batch[i].traffic.toolObservations = extractToolObservations(batch[i].traffic)
		}
	}
	for {
		err := s.applyBatch(batch)
		s.queueMu.Lock()
		if err == nil {
			recovered := s.writeErr != nil
			if recovered {
				s.queueStatus.WriteRecoveries++
				s.queueStatus.LastRecoveryAt = time.Now().UTC().Format(time.RFC3339Nano)
			}
			s.writeErr = nil
			s.notifySpaceLocked()
			s.queueMu.Unlock()
			if recovered {
				fmt.Fprintln(os.Stderr, "[Logger-Recovery] 日志数据库已恢复，继续写入已接收的日志")
			}
			return nil
		}
		s.writeErr = fmt.Errorf("日志批次暂未落库，将保留缓冲并重试: %w", err)
		s.queueStatus.WriteFailures++
		s.queueStatus.LastWriteFailureAt = time.Now().UTC().Format(time.RFC3339Nano)
		err = s.writeErr
		for done := range s.flushWaiters {
			done <- err
			delete(s.flushWaiters, done)
		}
		s.notifySpaceLocked()
		s.queueMu.Unlock()
		s.reportError(err)
		timer := time.NewTimer(time.Second)
		select {
		case <-s.done:
			timer.Stop()
			err = fmt.Errorf("关闭日志存储时仍有记录未落库: %w", err)
			s.queueMu.Lock()
			s.writeErr = err
			s.queueMu.Unlock()
			return err
		case <-timer.C:
		}
	}
}

func (s *Store) notifySpaceLocked() {
	close(s.spaceReady)
	s.spaceReady = make(chan struct{})
}

// applyBatch / VACUUM 必须整段占用写连接；cleanupLoop 的自动清理同样串行化，避免交错。
func (s *Store) applyBatch(batch []queuedWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(batch)
}

func (s *Store) applyBatchLocked(batch []queuedWrite) (err error) {
	defer func() {
		if err != nil {
			// 缓存可能来自当前未提交事务，回滚后不能再用作差分基准。
			s.clearDeltaBasesLocked()
		}
	}()
	if len(batch) == 1 && batch[0].kind == writeFlush {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始日志写入事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	statements := make(map[string]*sql.Stmt, 8)
	defer func() {
		for _, statement := range statements {
			_ = statement.Close()
		}
	}()
	requestIDs := make(map[string]struct{})
	for _, item := range batch {
		if err := s.applyLogWriteLocked(ctx, tx, statements, item); err != nil {
			return err
		}
		if item.kind == writeTraffic && item.traffic.RequestID != "" {
			requestIDs[item.traffic.RequestID] = struct{}{}
		}
		if item.kind == writeRequest && item.request.RequestID != "" {
			requestIDs[item.request.RequestID] = struct{}{}
		}
	}
	ids := make([]string, 0, len(requestIDs))
	for id := range requestIDs {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		if err := refreshRequestIndex(ctx, tx, ids); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE log_index_state SET
			traffic_id = COALESCE((SELECT MAX(id) FROM traffic_logs), 0),
			request_id = COALESCE((SELECT MAX(id) FROM request_logs), 0) WHERE singleton = 1`); err != nil {
			return fmt.Errorf("保存日志索引进度失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交日志写入事务失败: %w", err)
	}
	return nil
}

// 语句只在当前批次事务内复用，提交或回滚后统一关闭，不持有正文参数。
func execLogWrite(ctx context.Context, tx *sql.Tx, statements map[string]*sql.Stmt, query string, args ...any) (sql.Result, error) {
	statement := statements[query]
	if statement == nil {
		var err error
		statement, err = tx.PrepareContext(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("准备日志写入语句失败: %w", err)
		}
		statements[query] = statement
	}
	return statement.ExecContext(ctx, args...)
}

func (s *Store) applyLogWriteLocked(ctx context.Context, tx *sql.Tx, statements map[string]*sql.Stmt, item queuedWrite) error {
	var query string
	var args []any
	var bodyHash string
	switch item.kind {
	case writeFlush:
		return nil
	case writeApp:
		query = `INSERT INTO app_logs (unix_milli, timestamp, tag, message) VALUES (?, ?, ?, ?)`
		args = []any{item.app.UnixMilli, item.app.Timestamp, item.app.Tag, item.app.Message}
	case writeTraffic:
		storedBody := item.traffic.Body
		// 小型元数据保持内联；大型正文按内容寻址，轮次间不建立依赖链。
		if len(storedBody) >= minExternalBodyBytes && item.traffic.Phase != PhaseRequestStart && item.traffic.Phase != PhaseRequestEnd {
			bodyHash = logbody.HashLogText(storedBody)
			storedBody = ""
		}
		streamValue := 0
		if item.traffic.Stream {
			streamValue = 1
		}
		truncatedValue := 0
		if item.traffic.Truncated {
			truncatedValue = 1
		}
		query = `INSERT INTO traffic_logs (
			unix_milli, timestamp, request_id, attempt_id, phase, api_type, method, url,
			status_code, stream, headers_json, body, truncated, original_bytes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		args = []any{
			item.traffic.UnixMilli, item.traffic.Timestamp, item.traffic.RequestID, item.traffic.AttemptID,
			item.traffic.Phase, item.traffic.APIType, item.traffic.Method, item.traffic.URL,
			item.traffic.StatusCode, streamValue, item.traffic.HeadersJSON, storedBody,
			truncatedValue, item.traffic.OriginalBytes,
		}
	case writeRequest:
		query = `INSERT INTO request_logs (unix_milli, timestamp, request_id, api_type, payload_json) VALUES (?, ?, ?, ?, ?)`
		args = []any{item.request.UnixMilli, item.request.Timestamp, item.request.RequestID, item.request.APIType, string(item.request.Payload)}
	default:
		return fmt.Errorf("未知日志类型 %d", item.kind)
	}
	result, err := execLogWrite(ctx, tx, statements, query, args...)
	if err != nil {
		return fmt.Errorf("写入日志类型 %d 失败: %w", item.kind, err)
	}
	if bodyHash != "" {
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取流量日志 ID 失败: %w", err)
		}
		record, err := buildBodyRecord(ctx, tx, s, item.traffic, bodyHash)
		if err != nil {
			return err
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_bodies
			(body_hash, body, created_at, base_hash, prefix_runes, suffix_runes, encoding)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(body_hash) DO NOTHING`,
			record.hash, record.stored, item.traffic.UnixMilli, record.delta.baseHash, record.delta.prefixRunes, record.delta.suffixRunes, record.encoding); err != nil {
			return fmt.Errorf("写入去重正文失败: %w", err)
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_body_refs (traffic_id, body_hash) VALUES (?, ?)`, id, record.hash); err != nil {
			return fmt.Errorf("写入正文引用失败: %w", err)
		}
		if item.traffic.Phase == PhaseClientRequest && record.delta.baseHash == "" {
			s.rememberDeltaBaseLocked(item.traffic.RequestID, record.hash, item.traffic.Body)
		}
	}
	if item.kind == writeTraffic && contentPhase(item.traffic.Phase) {
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取正文状态流量 ID 失败: %w", err)
		}
		state := item.traffic.BodyState
		if state == "" {
			state = "stored"
			if item.traffic.Truncated {
				state = "truncated"
			}
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO traffic_body_state (traffic_id, unix_milli, state) VALUES (?, ?, ?)`, id, item.traffic.UnixMilli, state); err != nil {
			return fmt.Errorf("写入正文采集状态失败: %w", err)
		}
	}
	if item.kind == writeRequest && item.request.Availability != nil {
		sample := item.request.Availability
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("读取可用性请求日志 ID 失败: %w", err)
		}
		if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO availability_samples
			(request_log_id, unix_milli, kind, channel_id, model, candidate_id, outcome, reason, cooldown_until)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, item.request.UnixMilli, sample.Kind,
			sample.ChannelID, sample.Model, sample.CandidateID, sample.Outcome, sample.Reason, sample.CooldownUntil); err != nil {
			return fmt.Errorf("写入可用性样本失败: %w", err)
		}
	}
	if item.kind == writeTraffic {
		observations := item.traffic.toolObservations
		if len(observations) > 0 {
			id, err := result.LastInsertId()
			if err != nil {
				return fmt.Errorf("读取工具关联流量 ID 失败: %w", err)
			}
			for ordinal, observation := range observations {
				body, err := json.Marshal(observation)
				if err != nil {
					return fmt.Errorf("编码工具关联失败: %w", err)
				}
				if _, err := execLogWrite(ctx, tx, statements, `INSERT INTO log_tool_observations (traffic_id, ordinal, request_id, call_id, payload_json) VALUES (?, ?, ?, ?, ?)`,
					id, ordinal, item.traffic.RequestID, observation.CallID, string(body)); err != nil {
					return fmt.Errorf("写入工具关联失败: %w", err)
				}
			}
		}
	}
	return nil
}

// 诊断直接写 stderr，避免重新进入日志队列；故障持续时最多每 10 秒输出一次。
func (s *Store) reportError(err error) {
	if s == nil {
		fmt.Fprintf(os.Stderr, "[Logger-Write] %v\n", err)
		return
	}
	s.diagnosticMu.Lock()
	defer s.diagnosticMu.Unlock()
	if time.Since(s.lastDiagnostic) < 10*time.Second {
		return
	}
	s.lastDiagnostic = time.Now()
	fmt.Fprintf(os.Stderr, "[Logger-Write] %v\n", err)
}
