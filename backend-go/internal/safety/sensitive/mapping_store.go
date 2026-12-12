package sensitive

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 加密持久化映射库：
// 明文列 AES-256-GCM 加密（每行独立随机 nonce），等值查找索引用
// HMAC-SHA256(macKey, original) 而非裸哈希——只偷到数据库文件的人
// 无法对手机号等有限字符集做彩虹表反查。
// 主密钥 32 字节存独立文件（0600），HKDF-SHA256 派生 enc/mac 两把子钥。
//
// 语义：mask 模式下 Vault 在请求内存未命中时查询持久库，复用跨重启占位符。
// 持久库读写失败均显式返回错误，不能生成无法一致还原的替代映射。

const (
	mappingTTL           = 90 * 24 * time.Hour
	mappingMaxRows       = 100_000
	mappingTimeLayout    = "2006-01-02T15:04:05.000000000Z07:00"
	mappingPurgeEvery    = 24 * time.Hour
	masterKeyFilePerm    = 0600
	mappingIOTimeout     = 2 * time.Second
	mappingLookupBatch   = 128
	hkdfSaltMappingStore = "api-proxy-redaction-mappings-v1"
)

var (
	// ErrMappingStoreClosed 表示映射库已关闭。
	ErrMappingStoreClosed = errors.New("映射库已关闭")
)

// MappingStore 是加密持久化的占位符↔原文映射库。
type MappingStore struct {
	db               *sql.DB
	readDB           *sql.DB
	masterKeyPath    string
	mu               sync.RWMutex
	closed           bool
	closeOnce        sync.Once
	purgeInterval    func() time.Duration
	encKey           [32]byte
	macKey           [32]byte
	purgeStop        chan struct{}
	purgeDone        chan struct{}
	purgeOnce        sync.Once
	placeholderState placeholderKeyState
	scopeCache       scopeMappingCache
}

// NewMappingStore 打开（或创建）映射库并加载/生成主密钥。
// masterKeyPath 指向 32 字节主密钥文件；文件不存在时生成随机密钥并写入（0600）。
// masterKeyPath 为空表示"仅进程内"（不落盘）——返回 nil store，调用方按无持久化处理。
func NewMappingStore(dbPath, masterKeyPath string, purgeInterval ...func() time.Duration) (*MappingStore, error) {
	dbPath = strings.TrimSpace(dbPath)
	masterKeyPath = strings.TrimSpace(masterKeyPath)
	if dbPath == "" || masterKeyPath == "" {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("创建映射库目录失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(masterKeyPath), 0755); err != nil {
		return nil, fmt.Errorf("创建主密钥目录失败: %w", err)
	}
	masterKey, err := loadOrCreateMasterKey(masterKeyPath)
	if err != nil {
		return nil, err
	}
	encKey, macKey := deriveMappingKeys(masterKey)

	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=cache_size(-512)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开映射库失败: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	interval := func() time.Duration { return mappingPurgeEvery }
	if len(purgeInterval) > 0 && purgeInterval[0] != nil {
		interval = purgeInterval[0]
	}
	store := &MappingStore{
		db:            db,
		masterKeyPath: masterKeyPath,
		encKey:        encKey,
		macKey:        macKey,
		purgeInterval: interval,
		purgeStop:     make(chan struct{}),
		purgeDone:     make(chan struct{}),
	}
	store.placeholderState.store = store
	if err := store.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// 启动即清理一次过期/超额行，之后按配置周期维护。
	if err := store.Purge(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// WAL 下只读事务无需排队等待写连接。内存库不能跨连接共享。
	store.readDB = db
	if dbPath != ":memory:" {
		reader, err := sql.Open("sqlite", dbPath+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=cache_size(-512)")
		if err != nil {
			return nil, errors.Join(fmt.Errorf("打开映射只读连接失败: %w", err), db.Close())
		}
		reader.SetMaxOpenConns(4)
		reader.SetMaxIdleConns(2)
		if err := reader.Ping(); err != nil {
			return nil, errors.Join(fmt.Errorf("初始化映射只读连接失败: %w", err), reader.Close(), db.Close())
		}
		store.readDB = reader
	}
	go store.purgeLoop()
	return store, nil
}

func loadOrCreateMasterKey(path string) ([]byte, error) {
	if key, err := os.ReadFile(path); err == nil {
		if len(key) != 32 {
			return nil, fmt.Errorf("主密钥文件 %s 长度非法（期望 32 字节，实际 %d）", path, len(key))
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取主密钥文件失败: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成主密钥失败: %w", err)
	}
	if err := os.WriteFile(path, key, masterKeyFilePerm); err != nil {
		return nil, fmt.Errorf("写入主密钥文件失败: %w", err)
	}
	return key, nil
}

// deriveMappingKeys 用 HKDF-SHA256 从主密钥派生 enc/mac 两把子钥（RFC 5869，
// salt 固定、info 区分用途；标准库无直接 HKDF，Expand 语义十行实现，不引依赖）。
func deriveMappingKeys(masterKey []byte) (encKey, macKey [32]byte) {
	// Extract: PRK = HMAC(salt, IKM)
	extractor := hmac.New(sha256.New, []byte(hkdfSaltMappingStore))
	extractor.Write(masterKey)
	prk := extractor.Sum(nil)
	// Expand: T(1) = HMAC(PRK, info || 0x01)，T(2) = HMAC(PRK, T(1) || info || 0x02)
	encKey = hkdfExpandBlock(prk, []byte("enc"))
	macKey = hkdfExpandBlock(prk, []byte("mac"))
	return encKey, macKey
}

func hkdfExpandBlock(prk, info []byte) [32]byte {
	mac := hmac.New(sha256.New, prk)
	mac.Write(info)
	mac.Write([]byte{0x01})
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}

func (s *MappingStore) initSchema() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS redaction_mappings (
		placeholder TEXT PRIMARY KEY,
		type TEXT NOT NULL DEFAULT '',
		original_hmac BLOB NOT NULL,
		original_ct BLOB NOT NULL,
		created_at TEXT NOT NULL,
		last_access TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("初始化映射表失败: %w", err)
	}
	statements := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_redaction_hmac ON redaction_mappings(original_hmac)`,
		`CREATE INDEX IF NOT EXISTS idx_redaction_lru ON redaction_mappings(last_access)`,
	}
	for _, statement := range statements {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("初始化映射索引失败: %w", err)
		}
	}
	// 用触发器维护行数，写入时按 LRU 释放一条；避免每次新映射都 COUNT 全表。
	capacityStatements := []string{
		`CREATE TABLE IF NOT EXISTS redaction_mapping_count (id INTEGER PRIMARY KEY CHECK(id = 1), row_count INTEGER NOT NULL)`,
		`INSERT OR REPLACE INTO redaction_mapping_count (id, row_count) SELECT 1, COUNT(*) FROM redaction_mappings`,
		`CREATE TRIGGER IF NOT EXISTS redaction_mapping_count_delete AFTER DELETE ON redaction_mappings BEGIN UPDATE redaction_mapping_count SET row_count = row_count - 1 WHERE id = 1; END`,
		fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS redaction_mapping_capacity_insert AFTER INSERT ON redaction_mappings BEGIN
			UPDATE redaction_mapping_count SET row_count = row_count + 1 WHERE id = 1;
			DELETE FROM redaction_mappings WHERE placeholder IN (SELECT placeholder FROM redaction_mappings WHERE placeholder <> NEW.placeholder ORDER BY last_access ASC, rowid ASC LIMIT 1)
				AND (SELECT row_count FROM redaction_mapping_count WHERE id = 1) > %d;
		END`, mappingMaxRows),
	}
	for _, statement := range capacityStatements {
		if _, err := s.db.Exec(statement); err != nil {
			return fmt.Errorf("初始化持久映射容量保护失败: %w", err)
		}
	}
	return s.initScopeSchema()
}

func (s *MappingStore) purgeLoop() {
	defer close(s.purgeDone)
	cacheTicker := time.NewTicker(time.Minute)
	defer cacheTicker.Stop()
	lastPurge := time.Now()
	previousRead, previousWrite := s.readDB.Stats(), s.db.Stats()
	for {
		select {
		case now := <-cacheTicker.C:
			s.scopeCache.purge(now)
			read, write := s.readDB.Stats(), s.db.Stats()
			if read.WaitCount > previousRead.WaitCount || write.WaitCount > previousWrite.WaitCount {
				log.Printf("[SensitiveData-DB] 最近一分钟连接池等待读 %d 次 (%s)，写 %d 次 (%s)",
					read.WaitCount-previousRead.WaitCount, read.WaitDuration-previousRead.WaitDuration,
					write.WaitCount-previousWrite.WaitCount, write.WaitDuration-previousWrite.WaitDuration)
			}
			previousRead, previousWrite = read, write
			if now.Sub(lastPurge) < s.purgeInterval() {
				continue
			}
			if err := s.Purge(); err != nil {
				log.Printf("[SensitiveData-Purge] 清理持久映射失败: %v", err)
			}
			lastPurge = now
		case <-s.purgeStop:
			return
		}
	}
}

// MappingLookup 是一次持久库查询的结果。
type MappingLookup struct {
	// Found 为 true 时 Placeholder / Original 有效。
	Found       bool
	Placeholder string
	Original    string
}

// LookupOriginal 按原文查占位符（掩码方向）。store 为 nil（仅进程内）时恒 miss。
func (s *MappingStore) LookupOriginal(original string) (MappingLookup, error) {
	return s.lookupOriginal(context.Background(), original)
}

func (s *MappingStore) lookupOriginal(ctx context.Context, original string) (MappingLookup, error) {
	stored, err := s.lookupOriginals(ctx, []string{original})
	if err != nil {
		return MappingLookup{}, err
	}
	placeholder, found := stored[original]
	if !found {
		return MappingLookup{}, nil
	}
	return MappingLookup{Found: true, Placeholder: placeholder, Original: original}, nil
}

// lookupOriginals 批量复用原文映射，同一批在一条 SQL 中刷新访问时间。
// 保留同步落库、TTL/LRU 与错误传播语义，避免长历史逐条提交 UPDATE。
func (s *MappingStore) lookupOriginals(ctx context.Context, originals []string) (map[string]string, error) {
	if s == nil || len(originals) == 0 {
		return nil, nil
	}
	if err := s.ensureOpen(); err != nil {
		return nil, err
	}
	stored := make(map[string]string, len(originals))
	for start := 0; start < len(originals); start += mappingLookupBatch {
		end := min(start+mappingLookupBatch, len(originals))
		if err := s.lookupOriginalBatch(ctx, originals[start:end], stored); err != nil {
			return nil, err
		}
	}
	return stored, nil
}

func (s *MappingStore) lookupOriginalBatch(ctx context.Context, originals []string, stored map[string]string) error {
	byHMAC := make(map[string]string, len(originals))
	args := make([]any, 1, len(originals)+1)
	args[0] = time.Now().UTC().Format(mappingTimeLayout)
	for _, original := range originals {
		digest := s.hmacOriginal(original)
		byHMAC[string(digest)] = original
		args = append(args, digest)
	}
	ctx, cancel := context.WithTimeout(ctx, mappingIOTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `UPDATE redaction_mappings SET last_access = ? WHERE original_hmac IN (`+
		strings.Repeat("?,", len(originals)-1)+`?) RETURNING original_hmac, placeholder`, args...)
	if err != nil {
		return fmt.Errorf("批量查询持久映射失败: %w", err)
	}
	if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var digest []byte
		var placeholder string
		if err := row.Scan(&digest, &placeholder); err != nil {
			return fmt.Errorf("读取持久映射批次失败: %w", err)
		}
		original, ok := byHMAC[string(digest)]
		if !ok {
			return fmt.Errorf("持久映射批次返回未知原文索引")
		}
		stored[original] = placeholder
		return nil
	}); err != nil {
		return fmt.Errorf("读取持久映射批次失败: %w", err)
	}
	return nil
}

// LookupPlaceholder 按占位符查原文（还原方向），并刷新 last_access。
func (s *MappingStore) LookupPlaceholder(placeholder string) (MappingLookup, error) {
	return s.lookupPlaceholder(context.Background(), placeholder)
}

func (s *MappingStore) lookupPlaceholder(ctx context.Context, placeholder string) (MappingLookup, error) {
	if s == nil {
		return MappingLookup{}, nil
	}
	if err := s.ensureOpen(); err != nil {
		return MappingLookup{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, mappingIOTimeout)
	defer cancel()
	// 读取与刷新访问时间合并为一次写语句，保持 TTL/LRU 语义和同步错误传播。
	row := s.db.QueryRowContext(ctx, `UPDATE redaction_mappings SET last_access = ? WHERE placeholder = ? RETURNING original_ct`,
		time.Now().UTC().Format(mappingTimeLayout), placeholder)
	var ciphertext []byte
	if err := row.Scan(&ciphertext); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MappingLookup{}, nil
		}
		return MappingLookup{}, fmt.Errorf("查询持久映射失败: %w", err)
	}
	original, err := s.decrypt(ciphertext)
	if err != nil {
		return MappingLookup{}, fmt.Errorf("解密持久映射失败: %w", err)
	}
	return MappingLookup{Found: true, Placeholder: placeholder, Original: string(original)}, nil
}

// PutMapping 写入一条映射（原文已存在时复用既有占位符）。
func (s *MappingStore) PutMapping(original, typeTag, placeholder string) error {
	_, err := s.putMapping(context.Background(), original, typeTag, placeholder)
	return err
}

type mappingWrite struct {
	original, kind, placeholder string
}

func (s *MappingStore) putMapping(ctx context.Context, original, typeTag, placeholder string) (string, error) {
	if s == nil {
		return placeholder, nil
	}
	batch := []mappingWrite{{original, typeTag, placeholder}}
	if err := s.putMappings(ctx, batch); err != nil {
		return "", err
	}
	return batch[0].placeholder, nil
}

// 每批一条原子语句。并发请求可先写入同一原值，必须采用库中最终占位符。
// RETURNING 顺序不保证与 VALUES 相同，按 HMAC 回填。
func (s *MappingStore) putMappings(ctx context.Context, batch []mappingWrite) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	for len(batch) > 0 {
		n := min(len(batch), mappingLookupBatch)
		if err := s.writeMappingBatch(ctx, batch[:n]); err != nil {
			return err
		}
		batch = batch[n:]
	}
	return nil
}

func (s *MappingStore) writeMappingBatch(ctx context.Context, batch []mappingWrite) error {
	args := make([]any, 0, 6*len(batch))
	indices := make(map[string]int, len(batch))
	now := time.Now().UTC().Format(mappingTimeLayout)
	for i, item := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(item.original) == "" || strings.TrimSpace(item.placeholder) == "" {
			return fmt.Errorf("持久映射的原文与占位符不能为空")
		}
		ciphertext, err := s.encrypt([]byte(item.original))
		if err != nil {
			return fmt.Errorf("加密持久映射失败: %w", err)
		}
		key := s.hmacOriginal(item.original)
		indices[string(key)] = i
		args = append(args, item.placeholder, item.kind, key, ciphertext, now, now)
	}
	ctx, cancel := context.WithTimeout(ctx, mappingIOTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `INSERT INTO redaction_mappings
		(placeholder, type, original_hmac, original_ct, created_at, last_access) VALUES `+
		strings.Repeat("(?,?,?,?,?,?),", len(batch)-1)+`(?,?,?,?,?,?)
		ON CONFLICT(original_hmac) DO UPDATE SET last_access = excluded.last_access RETURNING original_hmac, placeholder`, args...)
	if err != nil {
		return fmt.Errorf("写入持久映射失败: %w", err)
	}
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var key []byte
		var placeholder string
		if err := row.Scan(&key, &placeholder); err != nil {
			return err
		}
		i, ok := indices[string(key)]
		if !ok {
			return fmt.Errorf("映射写入返回未知原文索引")
		}
		batch[i].placeholder = placeholder
		delete(indices, string(key))
		return nil
	})
	if err != nil {
		return fmt.Errorf("读取映射写入结果失败: %w", err)
	}
	if len(indices) != 0 {
		return fmt.Errorf("持久映射写入结果不完整")
	}
	return nil
}

// Purge 清理过期（TTL）与超额（LRU）行。
func (s *MappingStore) Purge() error {
	if s == nil {
		return nil
	}
	if err := s.ensureOpen(); err != nil {
		return err
	}
	cutoff := time.Now().UTC().Add(-mappingTTL).Format(mappingTimeLayout)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM redaction_mappings WHERE last_access <= ?`, cutoff); err != nil {
		return fmt.Errorf("清理过期映射失败: %w", err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM redaction_mappings`).Scan(&count); err != nil {
		return fmt.Errorf("统计映射行数失败: %w", err)
	}
	if count > mappingMaxRows {
		excess := count - mappingMaxRows
		if _, err := s.db.ExecContext(ctx, `DELETE FROM redaction_mappings WHERE placeholder IN (
			SELECT placeholder FROM redaction_mappings ORDER BY last_access ASC, rowid ASC LIMIT ?)`, excess); err != nil {
			return fmt.Errorf("清理超额映射失败: %w", err)
		}
	}
	return nil
}

// RowCount 返回当前行数（测试与运维观测用）。
func (s *MappingStore) RowCount() (int, error) {
	if s == nil {
		return 0, nil
	}
	if err := s.ensureOpen(); err != nil {
		return 0, err
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM redaction_mappings`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// Close 幂等关闭数据库与清理循环。
func (s *MappingStore) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.scopeCache.close()
		s.purgeOnce.Do(func() { close(s.purgeStop) })
		<-s.purgeDone
		if s.readDB != s.db {
			closeErr = s.readDB.Close()
		}
		closeErr = errors.Join(closeErr, s.db.Close())
	})
	return closeErr
}

func (s *MappingStore) ensureOpen() error {
	if s == nil || s.db == nil {
		return ErrMappingStoreClosed
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ErrMappingStoreClosed
	}
	return nil
}

// PlaceholderKey 返回占位符派生密钥（从主密钥 HKDF 派生，info="placeholder"）。
// Vault 在持久模式下用它替代进程随机密钥，保证同一原文跨重启生成同一占位符。
// 派生与 deriveMappingKeys 同构但 info 不同，与 enc/mac 子钥互不等值。
func (s *MappingStore) PlaceholderKey() ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("映射库未初始化")
	}
	if err := s.ensureOpen(); err != nil {
		return nil, err
	}
	// 主密钥不长期驻留内存：派生时从密钥文件重读，用后丢弃。
	// 映射库构造时已校验过文件，此处重读失败按错误处理（fail-closed）。
	key, err := os.ReadFile(s.masterKeyPath)
	if err != nil {
		return nil, fmt.Errorf("读取主密钥失败: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("主密钥文件长度非法")
	}
	extractor := hmac.New(sha256.New, []byte(hkdfSaltMappingStore))
	extractor.Write(key)
	prk := extractor.Sum(nil)
	derived := hkdfExpandBlock(prk, []byte("placeholder"))
	return derived[:], nil
}

func (s *MappingStore) hmacOriginal(original string) []byte {
	mac := hmac.New(sha256.New, s.macKey[:])
	mac.Write([]byte(original))
	return mac.Sum(nil)
}

// encrypt 以 AES-256-GCM 加密，输出 nonce || ciphertext||tag。
func (s *MappingStore) encrypt(plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func (s *MappingStore) decrypt(ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return nil, fmt.Errorf("密文长度非法")
	}
	nonce, body := ciphertext[:gcm.NonceSize()], ciphertext[gcm.NonceSize():]
	return gcm.Open(nil, nonce, body, nil)
}
