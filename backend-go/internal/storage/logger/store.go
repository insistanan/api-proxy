package logger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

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

func logDatabaseURI(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("日志数据库路径不能为空")
	}
	if path == ":memory:" {
		return "file:app_logs_" + NewRequestID(), nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("解析日志数据库路径失败: %w", err)
	}
	absPath = filepath.ToSlash(absPath)
	if !strings.HasPrefix(absPath, "/") {
		absPath = "/" + absPath
	}
	return (&url.URL{Scheme: "file", Path: absPath}).String(), nil
}

func openSQLite(dsn string, connections int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开日志数据库失败: %w", err)
	}
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	db.SetConnMaxLifetime(0)
	ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接日志数据库失败: %w", err)
	}
	return db, nil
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
	return openWithPolicy(path, nil)
}

func openWithPolicy(path string, provider func() StoragePolicy, cleanupInterval ...func() time.Duration) (*Store, error) {
	interval := func() time.Duration { return time.Minute }
	if len(cleanupInterval) > 0 && cleanupInterval[0] != nil {
		interval = cleanupInterval[0]
	}
	if provider != nil {
		if err := validateStoragePolicy(provider()); err != nil {
			return nil, err
		}
	}
	path = strings.TrimSpace(path)
	uri, err := logDatabaseURI(path)
	if err != nil {
		return nil, err
	}
	writeMode, readMode := "rwc", "ro"
	// 与其他业务库统一页缓存与内存临时表预算。
	pragmas := "&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(3000)&_pragma=cache_size(-4096)&_pragma=temp_store(MEMORY)"
	if path == ":memory:" {
		writeMode, readMode = "memory&cache=shared", "memory&cache=shared"
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return nil, fmt.Errorf("创建日志数据库目录失败: %w", err)
		}
		// auto_vacuum 只对空库生效：仅在新文件上声明，旧库保持原模式。
		// 新建日志库以后删除正文只会把空闲页留在尾部，由清理循环分批 incremental_vacuum 截断。
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			pragmas += "&_pragma=auto_vacuum(2)"
		}
	}
	db, err := openSQLite(uri+"?mode="+writeMode+pragmas, 1)
	if err != nil {
		return nil, err
	}
	if err := initLogSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	readDB, err := openSQLite(uri+"?mode="+readMode+"&_pragma=query_only(1)&_pragma=busy_timeout(3000)&_pragma=cache_size(-4096)&_pragma=temp_store(MEMORY)", 2)
	if err != nil {
		_ = db.Close()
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
		_ = readDB.Close()
		_ = db.Close()
		return nil, fmt.Errorf("读取日志库回收模式失败: %w", err)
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
	uri, err := logDatabaseURI(path)
	if err != nil {
		return nil, err
	}
	db, err := openSQLite(uri+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)&_pragma=cache_size(-4096)&_pragma=temp_store(MEMORY)", 2)
	if err != nil {
		return nil, err
	}
	store := &Store{
		readDB:   db,
		dbPath:   path,
		readOnly: true,
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'traffic_body_refs'`).Scan(&count); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("读取日志正文存储结构失败: %w", err)
	}
	store.bodyRefs = count > 0
	// 旧库可能没有 base_hash 等差分层列；只有材料齐备时才按差分读取。
	store.bodyParts = false
	if store.bodyRefs {
		var partColumns int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('traffic_bodies')
			WHERE name IN ('base_hash', 'prefix_runes', 'suffix_runes', 'encoding')`).Scan(&partColumns); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("读取日志正文差分结构失败: %w", err)
		}
		store.bodyParts = partColumns == 4
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'log_request_index'`).Scan(&count); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("读取日志摘要索引结构失败: %w", err)
	}
	store.requestIndex = count > 0
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'log_tool_observations'`).Scan(&count); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("读取工具关联索引结构失败: %w", err)
	}
	store.toolIndex = store.requestIndex && count > 0
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'traffic_body_state'`).Scan(&count); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("读取正文采集状态结构失败: %w", err)
	}
	store.bodyStates = count > 0
	return store, nil
}

func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.dbPath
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

func (s *Store) RecordAppLog(entry AppLog) error {
	entry = normalizeAppLog(entry)
	entry.Tag = strings.Clone(entry.Tag)
	entry.Message = strings.Clone(entry.Message)
	return s.record(queuedWrite{kind: writeApp, app: entry})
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
		if s.readDB != nil {
			s.closeErr = errors.Join(s.closeErr, s.readDB.Close())
		}
		if s.db != nil {
			s.closeErr = errors.Join(s.closeErr, s.db.Close())
		}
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
