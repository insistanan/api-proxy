package modelsuggestions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

var ErrInvalid = errors.New("模型建议无效")

type Entry struct {
	Name      string   `json:"name"`
	Protocols []string `json:"protocols"`
}

type Store struct {
	db *sql.DB
}

func Open(ctx context.Context, path string) (*Store, error) {
	return sqlitedb.OpenInitialized(path, func(db *sql.DB) (*Store, error) {
		return &Store{db: db}, initialize(ctx, db)
	})
}

func initialize(ctx context.Context, db *sql.DB) error {
	// 即使用户清空目录，重启也不会补回默认数据。
	return sqlitedb.InitializeV1(ctx, db, "ModelSuggestions", "模型建议数据库", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE model_suggestions (
		position INTEGER PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		protocols TEXT NOT NULL
	)`); err != nil {
			return err
		}
		return insertEntries(ctx, tx, defaultEntries())
	})
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) List(ctx context.Context) ([]Entry, error) {
	return sqlitedb.QueryList(ctx, s.db, func(row sqlitedb.Scanner, entry *Entry) error {
		var protocols string
		if err := row.Scan(&entry.Name, &protocols); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(protocols), &entry.Protocols); err != nil {
			return fmt.Errorf("读取模型 %q 的协议: %w", entry.Name, err)
		}
		return nil
	}, `SELECT name, protocols FROM model_suggestions ORDER BY position`)
}

func (s *Store) Save(ctx context.Context, entries []Entry) ([]Entry, error) {
	normalized, err := normalizeEntries(entries)
	if err != nil {
		return nil, err
	}
	if err := sqlitedb.WithWriteTx(ctx, s.db, "ModelSuggestions", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM model_suggestions`); err != nil {
			return err
		}
		return insertEntries(ctx, tx, normalized)
	}); err != nil {
		return nil, err
	}
	return normalized, nil
}

func normalizeEntries(entries []Entry) ([]Entry, error) {
	kinds := config.ChannelKinds()
	names := make(map[string]struct{}, len(entries))
	normalized := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" || name == "*" || strings.ContainsAny(name, "\r\n\x00") {
			return nil, fmt.Errorf("%w: 模型名不能为空、使用通配符或包含换行与空字符", ErrInvalid)
		}
		if _, exists := names[name]; exists {
			return nil, fmt.Errorf("%w: 模型名 %q 重复", ErrInvalid, name)
		}
		names[name] = struct{}{}
		protocols := []string{}
		for _, protocol := range entry.Protocols {
			if !slices.Contains(kinds, protocol) {
				return nil, fmt.Errorf("%w: 模型 %q 的协议 %q 不受支持", ErrInvalid, name, protocol)
			}
			if !slices.Contains(protocols, protocol) {
				protocols = append(protocols, protocol)
			}
		}
		normalized = append(normalized, Entry{Name: name, Protocols: protocols})
	}
	return normalized, nil
}

func insertEntries(ctx context.Context, tx *sql.Tx, entries []Entry) error {
	for position, entry := range entries {
		protocols, err := json.Marshal(entry.Protocols)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_suggestions (position, name, protocols) VALUES (?, ?, ?)`, position, entry.Name, string(protocols)); err != nil {
			return fmt.Errorf("保存模型 %q: %w", entry.Name, err)
		}
	}
	return nil
}

func defaultEntries() []Entry {
	// 共用模型只登记一次；各协议原有候选的相对顺序保持不变。
	groups := []struct {
		protocols []string
		names     []string
	}{
		{[]string{"messages"}, []string{"opus", "sonnet", "haiku"}},
		{[]string{"responses"}, []string{"codex", "codex-auto-review"}},
		{[]string{"chat"}, []string{"gpt-4o", "gpt-4.1"}},
		{[]string{"responses", "chat"}, []string{"gpt-5"}},
		{[]string{"responses"}, []string{"gpt-5.2", "gpt-5.3", "gpt-5.3-codex", "gpt-5.4", "gpt-5.4-mini", "gpt-5.5", "gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra"}},
		{[]string{"chat"}, []string{"o3", "o4-mini"}},
		{[]string{"gemini"}, []string{"gemini-flash", "gemini-pro"}},
		{[]string{"images"}, []string{"gpt-image-2.6-sunburst", "gpt-image-2.6-flare", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.5", "gpt-image-2", "gpt-image-1.5", "gpt-image-1-mini", "chatgpt-image-latest"}},
		{[]string{"embeddings"}, []string{"text-embedding-3-small", "text-embedding-3-large", "text-embedding-ada-002"}},
		{[]string{"decisions"}, []string{"cloudflare/clef"}},
	}
	var entries []Entry
	for _, group := range groups {
		for _, name := range group.names {
			entries = append(entries, Entry{Name: name, Protocols: group.protocols})
		}
	}
	return entries
}
