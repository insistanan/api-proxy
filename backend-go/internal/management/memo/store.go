package memo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Store struct {
	mu   sync.Mutex
	db   *sql.DB
	dir  string
	root *os.Root
}

func Open(ctx context.Context, path, dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	store, err := sqlitedb.OpenInitialized(path, func(db *sql.DB) (*Store, error) {
		err := sqlitedb.InitializeV1(ctx, db, "Memo", "备忘录", func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `CREATE TABLE memos (
			id TEXT PRIMARY KEY, kind TEXT NOT NULL, title TEXT NOT NULL, category TEXT NOT NULL,
			content TEXT NOT NULL, status TEXT NOT NULL, attachments TEXT NOT NULL,
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, revision TEXT NOT NULL
			); CREATE INDEX memos_order ON memos(updated_at DESC, id);`)
			return err
		})
		return &Store{db: db, dir: dir, root: root}, err
	})
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return store, nil
}

func (s *Store) Close() error { return errors.Join(s.root.Close(), s.db.Close()) }

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func newID() string {
	var value [16]byte
	_, _ = rand.Read(value[:]) // crypto/rand.Read 在熵源失败时终止进程。
	return hex.EncodeToString(value[:])
}

const columns = "id, kind, title, category, content, status, attachments, created_at, updated_at, revision"

func scanEntry(row sqlitedb.Scanner) (Entry, error) {
	var entry Entry
	var attachments string
	if err := row.Scan(&entry.ID, &entry.Kind, &entry.Title, &entry.Category, &entry.Content, &entry.Status, &attachments, &entry.CreatedAt, &entry.UpdatedAt, &entry.Revision); err != nil {
		return Entry{}, err
	}
	if err := json.Unmarshal([]byte(attachments), &entry.Attachments); err != nil {
		return Entry{}, fmt.Errorf("读取备忘录附件索引: %w", err)
	}
	return entry, nil
}

func (s *Store) List(ctx context.Context) ([]Entry, error) {
	return sqlitedb.QueryValues(ctx, s.db, scanEntry, `SELECT `+columns+` FROM memos ORDER BY updated_at DESC, id`)
}

func current(ctx context.Context, tx *sql.Tx, id, revision string) (Entry, error) {
	entry, err := scanEntry(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM memos WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	if revision == "" || revision != entry.Revision {
		return Entry{}, ErrConflict
	}
	return entry, nil
}

type CommittedError struct{ Err error }

func (e *CommittedError) Error() string {
	return "备忘录变更已保存，但附件收尾失败：" + e.Err.Error()
}
func (e *CommittedError) Unwrap() error { return e.Err }

func (s *Store) Delete(ctx context.Context, id, revision string) error {
	if !validID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := sqlitedb.WithWriteTx(ctx, s.db, "Memo", func(tx *sql.Tx) error {
		if _, err := current(ctx, tx, id, revision); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM memos WHERE id=?`, id)
		return err
	})
	if err != nil {
		return err
	}
	// 保留外部修改或新增的文件，附件目录移入回收区。
	if err := s.root.MkdirAll(".trash", 0700); err != nil {
		return &CommittedError{Err: err}
	}
	err = s.root.Rename(id, filepath.Join(".trash", id+"-"+newID()))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &CommittedError{Err: err}
	}
	return nil
}

func keepAttachments(old Entry, ids []string) ([]Attachment, error) {
	kept := make([]Attachment, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		found := false
		for _, attachment := range old.Attachments {
			if attachment.ID != id {
				continue
			}
			if seen[id] {
				return nil, fmt.Errorf("%w：附件重复", ErrInvalid)
			}
			seen[id], found = true, true
			kept = append(kept, attachment)
			break
		}
		if !found {
			return nil, fmt.Errorf("%w：附件不属于当前卡片", ErrInvalid)
		}
	}
	return kept, nil
}

func (s *Store) Save(ctx context.Context, id string, edit Edit, uploads []Upload) (_ Entry, resultErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	creating := id == ""
	if !creating && !validID(id) {
		return Entry{}, ErrNotFound
	}
	if creating {
		id = newID()
	}
	var written []string
	committed := false
	defer func() {
		if committed {
			return
		}
		for _, path := range written {
			resultErr = errors.Join(resultErr, s.root.Remove(path))
		}
	}()
	entry, err := sqlitedb.TxResult(ctx, s.db, nil, "Memo", func(tx *sql.Tx) (Entry, error) {
		var old Entry
		var err error
		if !creating {
			old, err = current(ctx, tx, id, edit.Revision)
			if err != nil {
				return Entry{}, err
			}
			if old.Kind != edit.Kind {
				return Entry{}, fmt.Errorf("%w：不能更改卡片类型", ErrInvalid)
			}
		}
		kept, err := keepAttachments(old, edit.KeepAttachments)
		if err != nil {
			return Entry{}, err
		}
		input, err := normalize(edit.Input, len(kept)+len(uploads))
		if err != nil {
			return Entry{}, err
		}
		for _, upload := range uploads {
			attachment, path, err := s.writeUpload(ctx, id, upload)
			if path != "" {
				written = append(written, path)
			}
			if err != nil {
				return Entry{}, err
			}
			kept = append(kept, attachment)
		}
		now := max(time.Now().UnixMilli(), old.UpdatedAt+1)
		entry := Entry{Input: input, ID: id, Attachments: kept, CreatedAt: old.CreatedAt, UpdatedAt: now, Revision: newID()}
		if creating {
			entry.CreatedAt = now
		}
		data, err := json.Marshal(kept)
		if err != nil {
			return Entry{}, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO memos (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, category=excluded.category, content=excluded.content,
		status=excluded.status, attachments=excluded.attachments, updated_at=excluded.updated_at, revision=excluded.revision`,
			id, input.Kind, input.Title, input.Category, input.Content, input.Status, string(data), entry.CreatedAt, now, entry.Revision)
		return entry, err
	})
	if err != nil {
		return Entry{}, err
	}
	committed = true
	return entry, nil
}
