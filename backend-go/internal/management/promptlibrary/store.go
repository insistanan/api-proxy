package promptlibrary

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sqlitedb.Open(path)
	if err != nil {
		return nil, err
	}
	if err := initialize(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Store{db: db}, nil
}

func initialize(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "PromptLibrary")
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version == 1 {
		return tx.Commit()
	}
	if version != 0 {
		return fmt.Errorf("不支持的提示词库版本: %d", version)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE prompts (
		id TEXT PRIMARY KEY, title TEXT NOT NULL, content TEXT NOT NULL,
		tags TEXT NOT NULL, pinned INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
	); CREATE INDEX prompts_order ON prompts(pinned DESC, updated_at DESC, id);
	PRAGMA user_version = 1;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

type scanner interface{ Scan(...any) error }

func scanEntry(row scanner) (Entry, error) {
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM prompts ORDER BY pinned DESC, updated_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func insert(ctx context.Context, tx *sql.Tx, input Input) (Entry, error) {
	now := time.Now().UnixMilli()
	entry := Entry{Input: input, ID: rand.Text(), CreatedAt: now, UpdatedAt: now}
	tags, err := json.Marshal(input.Tags)
	if err != nil {
		return Entry{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO prompts (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`, entry.ID, entry.Title, entry.Content, string(tags), entry.Pinned, now, now)
	return entry, err
}

func (s *Store) Create(ctx context.Context, input Input) (Entry, error) {
	input, err := normalize(input)
	if err != nil {
		return Entry{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer sqlitedb.Rollback(tx, "PromptLibrary")
	entry, err := insert(ctx, tx, input)
	if err != nil {
		return Entry{}, err
	}
	return entry, tx.Commit()
}

// 修订校验和写入处于同一事务，快速连续保存也会递增毫秒修订号。
func (s *Store) Update(ctx context.Context, id string, revision int64, input Input) (Entry, error) {
	input, err := normalize(input)
	if err != nil {
		return Entry{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer sqlitedb.Rollback(tx, "PromptLibrary")
	old, err := current(ctx, tx, id, revision)
	if err != nil {
		return Entry{}, err
	}
	tags, err := json.Marshal(input.Tags)
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{Input: input, ID: id, CreatedAt: old.CreatedAt, UpdatedAt: max(time.Now().UnixMilli(), old.UpdatedAt+1)}
	if _, err := tx.ExecContext(ctx, `UPDATE prompts SET title=?, content=?, tags=?, pinned=?, updated_at=? WHERE id=?`, input.Title, input.Content, string(tags), input.Pinned, entry.UpdatedAt, id); err != nil {
		return Entry{}, err
	}
	return entry, tx.Commit()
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "PromptLibrary")
	if _, err := current(ctx, tx, id, revision); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM prompts WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}
