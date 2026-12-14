package promptlibrary

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	return sqlitedb.OpenInitialized(path, func(db *sql.DB) (*Store, error) {
		return &Store{db: db}, initialize(ctx, db)
	})
}

func initialize(ctx context.Context, db *sql.DB) error {
	err := sqlitedb.InitializeV1(ctx, db, "PromptLibrary", "提示词库", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE prompts (
		id TEXT PRIMARY KEY, title TEXT NOT NULL, content TEXT NOT NULL,
		tags TEXT NOT NULL, pinned INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
	); CREATE INDEX prompts_order ON prompts(pinned DESC, updated_at DESC, id);`)
		return err
	})
	if err != nil {
		return err
	}
	// 独立表也需要在已有的 v1 提示词库上创建。
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS prompt_chains (
		id TEXT PRIMARY KEY, graph TEXT NOT NULL, updated_at INTEGER NOT NULL
	); CREATE TABLE IF NOT EXISTS prompt_chain_drafts (
		id TEXT PRIMARY KEY, chain_id TEXT NOT NULL, base_revision INTEGER NOT NULL,
		graph TEXT NOT NULL, updated_at INTEGER NOT NULL
	); CREATE TABLE IF NOT EXISTS prompt_library_seeds (
		name TEXT PRIMARY KEY
	)`)
	if err != nil {
		return err
	}
	return seedChainTemplates(ctx, db)
}

func (s *Store) Close() error { return s.db.Close() }

func scanEntry(row sqlitedb.Scanner) (Entry, error) {
	var entry Entry
	var tags string
	if err := row.Scan(&entry.ID, &entry.Title, &entry.Content, &tags, &entry.Pinned, &entry.CreatedAt, &entry.UpdatedAt); err != nil {
		return Entry{}, err
	}
	if err := json.Unmarshal([]byte(tags), &entry.Tags); err != nil {
		return Entry{}, fmt.Errorf("读取提示词标签: %w", err)
	}
	return entry, nil
}

const columns = "id, title, content, tags, pinned, created_at, updated_at"

func (s *Store) List(ctx context.Context) ([]Entry, error) {
	return sqlitedb.QueryValues(ctx, s.db, scanEntry, `SELECT `+columns+` FROM prompts ORDER BY pinned DESC, updated_at DESC, id`)
}

func insert(ctx context.Context, tx *sql.Tx, input Input) (Entry, error) {
	now := time.Now().UnixMilli()
	entry := Entry{Input: input, ID: rand.Text(), CreatedAt: now, UpdatedAt: now}
	tags := codec.MustMarshal(input.Tags)
	_, err := tx.ExecContext(ctx, `INSERT INTO prompts (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`, entry.ID, entry.Title, entry.Content, string(tags), entry.Pinned, now, now)
	return entry, err
}

func (s *Store) Create(ctx context.Context, input Input) (Entry, error) {
	input, err := normalize(input)
	if err != nil {
		return Entry{}, err
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "PromptLibrary", func(tx *sql.Tx) (Entry, error) {
		entry, err := insert(ctx, tx, input)
		if err != nil {
			return Entry{}, err
		}
		return entry, nil
	})
}

// 修订校验和写入处于同一事务，快速连续保存也会递增毫秒修订号。
func (s *Store) Update(ctx context.Context, id string, revision int64, input Input) (Entry, error) {
	input, err := normalize(input)
	if err != nil {
		return Entry{}, err
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "PromptLibrary", func(tx *sql.Tx) (Entry, error) {
		old, err := current(ctx, tx, id, revision)
		if err != nil {
			return Entry{}, err
		}
		tags := codec.MustMarshal(input.Tags)
		entry := Entry{Input: input, ID: id, CreatedAt: old.CreatedAt, UpdatedAt: max(time.Now().UnixMilli(), old.UpdatedAt+1)}
		if _, err := tx.ExecContext(ctx, `UPDATE prompts SET title=?, content=?, tags=?, pinned=?, updated_at=? WHERE id=?`, input.Title, input.Content, string(tags), input.Pinned, entry.UpdatedAt, id); err != nil {
			return Entry{}, err
		}
		return entry, nil
	})
}

func current(ctx context.Context, tx *sql.Tx, id string, revision int64) (Entry, error) {
	entry, err := scanEntry(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM prompts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	if revision <= 0 || entry.UpdatedAt != revision {
		return Entry{}, ErrConflict
	}
	return entry, nil
}

func (s *Store) Delete(ctx context.Context, id string, revision int64) error {
	return sqlitedb.WithWriteTx(ctx, s.db, "PromptLibrary", func(tx *sql.Tx) error {
		if _, err := current(ctx, tx, id, revision); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM prompts WHERE id=?`, id)
		return err
	})
}
