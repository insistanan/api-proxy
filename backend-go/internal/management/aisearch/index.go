package aisearch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Source struct {
	Channel    string `json:"channel"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	Requested  string `json:"requested,omitempty"`
	Revision   string `json:"revision"`
	Dimensions int    `json:"dimensions"`
}
type Settings struct {
	Source    *Source `json:"source"`
	Disabled  bool    `json:"disabled"`
	Protocol  string  `json:"protocol"`
	ChannelID string  `json:"channelId"`
	Model     string  `json:"model"`
	Revision  int64   `json:"revision"`
}
type Embed func(context.Context, Source, []string, bool) ([][]float32, error)
type Store struct {
	db    *sql.DB
	Embed Embed
	mu    sync.Mutex
}

func Open(path string, embed Embed) (*Store, error) {
	return sqlitedb.OpenInitialized(path, func(db *sql.DB) (*Store, error) {
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS prefs (id INTEGER PRIMARY KEY, value TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS docs (id INTEGER PRIMARY KEY AUTOINCREMENT,scope TEXT NOT NULL, fingerprint TEXT NOT NULL, item TEXT NOT NULL, refs TEXT NOT NULL, UNIQUE(scope,fingerprint));
 CREATE VIRTUAL TABLE IF NOT EXISTS words USING fts5(title,tags,body);
 CREATE TABLE IF NOT EXISTS indexes (key TEXT PRIMARY KEY, source TEXT NOT NULL, updated INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS vectors (key TEXT REFERENCES indexes(key) ON DELETE CASCADE,doc INTEGER REFERENCES docs(id) ON DELETE CASCADE, chunk INTEGER, data BLOB NOT NULL, PRIMARY KEY(key,doc,chunk));
 CREATE INDEX IF NOT EXISTS by_doc ON vectors(doc);`)
		if err != nil {
			return nil, err
		}
		return &Store{db: db, Embed: embed}, nil
	})
}
func (s *Store) Missing(ctx context.Context, key string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM docs WHERE NOT EXISTS (SELECT 1 FROM vectors WHERE key=? AND doc=docs.id))", key).Scan(&exists)
	return exists, err
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	var v Settings
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM prefs WHERE id=1").Scan(&raw)
	if err == sql.ErrNoRows {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	err = json.Unmarshal([]byte(raw), &v)
	return v, err
}
func (s *Store) Save(ctx context.Context, v Settings) error {
	previous := v.Revision
	v.Revision++
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO prefs VALUES(1,?) ON CONFLICT(id) DO UPDATE SET value=excluded.value WHERE json_extract(prefs.value,'$.revision')=?`, string(raw), previous)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("搜索配置已更新，请刷新后再保存")
	}
	return err
}
func tokens(text string) []string {
	var terms []string
	var prev rune
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			terms = append(terms, word.String())
			word.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flush()
			if prev != 0 {
				terms = append(terms, string([]rune{prev, r}))
			}
			terms = append(terms, string(r))
			prev = r
			continue
		}
		prev = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return terms
}

type document struct {
	Item
	refs []string
	row  int64
}

func digest(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func (s *Store) Sync(ctx context.Context, scope string, items []Item, force bool) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	docs := map[string]*document{}
	for _, item := range items {
		id := item.ID
		if scope == "Skills" {
			item.ID = ""
		}
		fp := digest(item)
		if docs[fp] == nil {
			docs[fp] = &document{Item: item}
		}
		docs[fp].refs = append(docs[fp].refs, id)
	}
	var added []int64
	err := sqlitedb.WithWriteTx(ctx, s.db, "Search", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,fingerprint,refs FROM docs WHERE scope=?", scope)
		if err != nil {
			return err
		}
		var removed []int64
		old := map[string]string{}
		err = sqlitedb.VisitRows(rows, func(r sqlitedb.Scanner) error {
			var key, refs string
			var id int64
			if err := r.Scan(&id, &key, &refs); err != nil {
				return err
			}
			if d := docs[key]; d != nil {
				d.row = id
				old[key] = refs
			} else {
				removed = append(removed, id)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, id := range removed {
			if _, err = tx.ExecContext(ctx, "DELETE FROM words WHERE rowid=?", id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM docs WHERE id=?", id); err != nil {
				return err
			}
		}
		for fp, d := range docs {
			slices.Sort(d.refs)
			refs, err := json.Marshal(d.refs)
			if err != nil {
				return err
			}
			if d.row != 0 {
				if old[fp] != string(refs) {
					if _, err = tx.ExecContext(ctx, "UPDATE docs SET refs=? WHERE id=?", string(refs), d.row); err != nil {
						return err
					}
				}
				if !force {
					continue
				}
				if _, err = tx.ExecContext(ctx, "DELETE FROM words WHERE rowid=?", d.row); err != nil {
					return err
				}
			} else {
				raw, err := json.Marshal(d.Item)
				if err != nil {
					return err
				}
				result, err := tx.ExecContext(ctx, "INSERT INTO docs(scope,fingerprint,item,refs) VALUES(?,?,?,?)", scope, fp, string(raw), string(refs))
				if err != nil {
					return err
				}
				d.row, err = result.LastInsertId()
				if err != nil {
					return err
				}
				added = append(added, d.row)
			}
			terms := func(t string) string { return strings.Join(tokens(t), " ") }
			if _, err = tx.ExecContext(ctx, "INSERT INTO words(rowid,title,tags,body) VALUES(?,?,?,?)", d.row, terms(d.Title), terms(d.labels()), terms(d.Content)); err != nil {
				return err
			}
		}
		return nil
	})
	return added, err
}
func (s *Store) RebuildMCP(ctx context.Context) error {
	items, err := sqlitedb.QueryValues(ctx, s.db, func(r sqlitedb.Scanner) (Item, error) {
		var raw string
		var d Item
		if err := r.Scan(&raw); err != nil {
			return d, err
		}
		err := json.Unmarshal([]byte(raw), &d)
		return d, err
	}, "SELECT item FROM docs WHERE scope='MCP'")
	if err != nil {
		return err
	}
	_, err = s.Sync(ctx, "MCP", items, true)
	return err
}
func (d Item) labels() string { return strings.Join(d.Tags, " ") + " " + d.Group + " " + d.Category }

type Index struct {
	Key        string `json:"key"`
	Source     Source `json:"source"`
	Updated    int64  `json:"updated"`
	Count      int    `json:"count"`
	Bytes      int    `json:"bytes"`
	Dimensions int    `json:"dimensions"`
}

func (s *Store) Overview(ctx context.Context) (map[string]int, []Index, error) {
	counts := map[string]int{}
	rows, err := s.db.QueryContext(ctx, "SELECT scope,count(*) FROM docs GROUP BY scope")
	if err != nil {
		return nil, nil, err
	}
	if err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var name string
		var n int
		if err := row.Scan(&name, &n); err != nil {
			return err
		}
		counts[name] = n
		return nil
	}); err != nil {
		return nil, nil, err
	}
	indexes, err := sqlitedb.QueryValues(ctx, s.db, func(r sqlitedb.Scanner) (Index, error) {
		var i Index
		var raw string
		if err := r.Scan(&i.Key, &raw, &i.Updated, &i.Count, &i.Bytes, &i.Dimensions); err != nil {
			return i, err
		}
		err := json.Unmarshal([]byte(raw), &i.Source)
		return i, err
	}, `SELECT i.key,i.source,i.updated,count(distinct v.doc),coalesce(sum(length(v.data)),0),coalesce(max(length(v.data)/4),0) FROM indexes i LEFT JOIN vectors v ON i.key=v.key GROUP BY i.key ORDER BY updated DESC`)
	return counts, indexes, err
}
func (s *Store) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, "DELETE FROM indexes WHERE key=?", key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("向量索引已不存在")
	}
	return err
}
