package sensitive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// AllowlistStore 将内容安全放行条目持久化在 SQLite（与拦截记录共用 .config/blocked-logs.db）。
// 精确字面量（mode="exact"）与通配模式（mode="wildcard"）分开保存，避免 config.json 膨胀，
// 也避免原文随配置导出和自动备份外泄。
type AllowlistStore struct{ auditDB }

const allowlistTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// ErrAllowlistStoreClosed 表示放行列表存储已关闭。
var ErrAllowlistStoreClosed = errors.New("放行列表存储已关闭")

// NewAllowlistStore 创建独立连接的放行列表存储（测试或单独使用时调用）。
func NewAllowlistStore(path string) (*AllowlistStore, error) {
	store, err := sqlitedb.OpenInitialized(path, NewAllowlistStoreWithDB)
	if err == nil {
		store.ownsDB = true
	}
	return store, err
}

// NewAllowlistStoreWithDB 借用共享 SQLite 连接，Close 不关闭底层数据库。
func NewAllowlistStoreWithDB(db *sql.DB) (*AllowlistStore, error) {
	store := &AllowlistStore{auditDB: auditDB{db: db}}
	if err := store.initSchema(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *AllowlistStore) initSchema() error {
	return s.initStatements("初始化内容安全放行列表表失败",
		`CREATE TABLE IF NOT EXISTS safety_allowlist_entries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			mode TEXT NOT NULL CHECK(mode IN ('exact', 'wildcard')),
			value TEXT NOT NULL,
			position INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			UNIQUE(mode, value)
		)`,
		`CREATE TABLE IF NOT EXISTS safety_allowlist_recovery (
			slot INTEGER PRIMARY KEY CHECK(slot = 1),
			commit_id TEXT NOT NULL,
			previous BLOB NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_safety_allowlist_mode_pos ON safety_allowlist_entries(mode, position ASC, id ASC)`,
	)
}

// LoadAllowlist 按保存顺序读取全部精确放行值与通配模式。
func (s *AllowlistStore) LoadAllowlist() (config.AllowlistEntrySnapshot, error) {
	if err := s.ensureOpen(); err != nil {
		return config.AllowlistEntrySnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT mode, value FROM safety_allowlist_entries ORDER BY mode ASC, position ASC, id ASC`)
	if err != nil {
		return config.AllowlistEntrySnapshot{}, fmt.Errorf("查询放行列表失败: %w", err)
	}
	var snapshot config.AllowlistEntrySnapshot
	if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var mode, value string
		if err := row.Scan(&mode, &value); err != nil {
			return err
		}
		switch config.AllowlistRuleMode(mode) {
		case config.AllowlistModeExact:
			snapshot.Entries = append(snapshot.Entries, value)
		case config.AllowlistModeWildcard:
			snapshot.Patterns = append(snapshot.Patterns, value)
		default:
			return errors.New("放行列表包含未知匹配模式")
		}
		return nil
	}); err != nil {
		return config.AllowlistEntrySnapshot{}, fmt.Errorf("读取放行列表失败: %w", err)
	}
	return snapshot, nil
}

// ReplaceAllowlist 在单事务内全量替换精确放行值与通配模式，保持顺序与唯一性。
func (s *AllowlistStore) ReplaceAllowlist(entries, patterns []string) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return sqlitedb.WithWriteTx(ctx, s.db, "SafetyAllowlist", func(tx *sql.Tx) error {
		return replaceAllowlistRows(ctx, tx, entries, patterns)
	})
}

// PrepareAllowlist 将旧快照和新规则一起提交，未完成的事务不能被另一笔混合保存覆盖。
func (s *AllowlistStore) PrepareAllowlist(commitID string, before, after config.AllowlistEntrySnapshot) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	previous, err := json.Marshal(before)
	if err != nil {
		return fmt.Errorf("编码放行列表恢复快照失败: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return sqlitedb.WithWriteTx(ctx, s.db, "SafetyAllowlist", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO safety_allowlist_recovery (slot, commit_id, previous) VALUES (1, ?, ?)`, commitID, previous); err != nil {
			return fmt.Errorf("保存放行列表恢复快照失败: %w", err)
		}
		return replaceAllowlistRows(ctx, tx, after.Entries, after.Patterns)
	})
}

// ResolveAllowlist 以配置文件的原子替换为提交点。恢复和清理同事务，可在重启时重复执行。
func (s *AllowlistStore) ResolveAllowlist(commitID string) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return sqlitedb.WithWriteTx(ctx, s.db, "SafetyAllowlist", func(tx *sql.Tx) error {
		var pending string
		var previous []byte
		err := tx.QueryRowContext(ctx, `SELECT commit_id, previous FROM safety_allowlist_recovery WHERE slot = 1`).Scan(&pending, &previous)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取放行列表恢复快照失败: %w", err)
		}
		if pending != commitID {
			var before config.AllowlistEntrySnapshot
			if err := json.Unmarshal(previous, &before); err != nil {
				return fmt.Errorf("解析放行列表恢复快照失败: %w", err)
			}
			if err := replaceAllowlistRows(ctx, tx, before.Entries, before.Patterns); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM safety_allowlist_recovery WHERE slot = 1`)
		return err
	})
}

func replaceAllowlistRows(ctx context.Context, tx *sql.Tx, entries, patterns []string) error {
	now := time.Now().UTC().Format(allowlistTimeLayout)
	if _, err := tx.ExecContext(ctx, `DELETE FROM safety_allowlist_entries`); err != nil {
		return fmt.Errorf("清理旧放行列表失败: %w", err)
	}
	insertGroup := func(mode config.AllowlistRuleMode, items []string) error {
		// 配置管理器已规整草稿。直接写入时也不能静默丢弃条目。
		for pos, value := range items {
			if value == "" {
				return fmt.Errorf("第 %d 条 %s 放行规则为空", pos+1, mode)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO safety_allowlist_entries (mode, value, position, created_at) VALUES (?, ?, ?, ?)`,
				string(mode), value, pos, now); err != nil {
				return fmt.Errorf("写入放行列表失败: %w", err)
			}
		}
		return nil
	}
	if err := insertGroup(config.AllowlistModeExact, entries); err != nil {
		return err
	}
	return insertGroup(config.AllowlistModeWildcard, patterns)
}

// Close 幂等关闭数据库连接。
func (s *AllowlistStore) Close() error {
	if s == nil {
		return nil
	}
	return s.close()
}

func (s *AllowlistStore) ensureOpen() error {
	if s == nil || !s.isOpen() {
		return ErrAllowlistStoreClosed
	}
	return nil
}
