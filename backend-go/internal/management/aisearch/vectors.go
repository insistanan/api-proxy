package aisearch

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (v Source) Key() string { v.Name = ""; v.Requested = ""; return digest(v) }
func encode(v []float32) ([]byte, error) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil, fmt.Errorf("模型返回空向量或非有限值")
	}
	data := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(float32(float64(x)/math.Sqrt(sum))))
	}
	return data, nil
}
func clip(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }
func chunks(d Item) []string {
	head := clip(d.Title+" "+d.labels(), 96)
	r := []rune(d.Content)
	size := 680
	if len(d.Content) > 2*len(r) {
		size = 320
	}
	var out []string
	for {
		out = append(out, strings.TrimSpace(head+"\n"+string(r[:min(len(r), size)])))
		if len(r) <= size {
			break
		}
		r = r[size-48:]
	}
	return out
}

type segment struct {
	id     int64
	part   int
	text   string
	vector []byte
}

func (s *Store) Build(ctx context.Context, source Source, force bool, progress func(int, int), only ...int64) error {
	key := source.Key()
	query := `SELECT id,item FROM docs`
	var args []any
	if !force {
		query += ` WHERE NOT EXISTS(SELECT 1 FROM vectors WHERE key=? AND doc=docs.id)`
		args = append(args, key)
		if len(only) > 0 {
			ids, err := json.Marshal(only)
			if err != nil {
				return err
			}
			query += " AND id IN (SELECT value FROM json_each(?))"
			args = append(args, string(ids))
		}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	var batch []segment
	if err = sqlitedb.VisitRows(rows, func(r sqlitedb.Scanner) error {
		var id int64
		var raw string
		var d Item
		if err := r.Scan(&id, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return err
		}
		for i, part := range chunks(d) {
			batch = append(batch, segment{id: id, part: i, text: part})
		}
		return nil
	}); err != nil {
		return err
	}
	if len(batch) == 0 && !force {
		return nil
	}
	dim := source.Dimensions
	if !force {
		var old int
		if err := s.db.QueryRowContext(ctx, "SELECT coalesce(max(length(data)/4),0) FROM vectors WHERE key=?", key).Scan(&old); err != nil {
			return err
		}
		if old > 0 {
			dim = old
		}
	}
	progress(0, len(batch))
	done := 0
	for parts := range slices.Chunk(batch, 16) {
		texts := make([]string, len(parts))
		for i, p := range parts {
			texts[i] = p.text
		}
		vectors, err := s.Embed(ctx, source, texts, false)
		if err != nil {
			return err
		}
		if len(vectors) != len(parts) {
			return fmt.Errorf("向量数与输入数不一致")
		}
		for i, v := range vectors {
			if dim == 0 {
				dim = len(v)
			}
			if len(v) != dim {
				return fmt.Errorf("向量维度变化，预期 %d，返回 %d", dim, len(v))
			}
			parts[i].vector, err = encode(v)
			if err != nil {
				return err
			}
		}
		done += len(parts)
		progress(done, len(batch))
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return sqlitedb.WithWriteTx(ctx, s.db, "SearchVectors", func(tx *sql.Tx) error {
		if force {
			if _, err := tx.ExecContext(ctx, "DELETE FROM indexes WHERE key=?", key); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO indexes VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET source=excluded.source,updated=excluded.updated`, key, string(raw), time.Now().UnixMilli()); err != nil {
			return err
		}
		for _, p := range batch {
			if _, err := tx.ExecContext(ctx, "INSERT INTO vectors SELECT ?,?,?,? WHERE EXISTS (SELECT 1 FROM docs WHERE id=?)", key, p.id, p.part, p.vector, p.id); err != nil {
				return fmt.Errorf("保存向量失败，内容可能已更新: %w", err)
			}
		}
		return nil
	})
}
func (s *Store) hasVectorIndex(ctx context.Context, scope string, source Source) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vectors JOIN docs ON doc=docs.id WHERE key=? AND scope=?)`, source.Key(), scope).Scan(&exists)
	return exists, err
}

func (s *Store) nearest(ctx context.Context, scope, q string, source Source) (map[int64]float64, error) {
	key := source.Key()
	has, err := s.hasVectorIndex(ctx, scope, source)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, nil
	}
	vs, err := s.Embed(ctx, source, []string{q}, true)
	if err != nil {
		return nil, err
	}
	if len(vs) != 1 {
		return nil, fmt.Errorf("查询向量数量错误")
	}
	v, err := encode(vs[0])
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT doc,data FROM vectors JOIN docs ON doc=docs.id WHERE key=? AND scope=?`, key, scope)
	if err != nil {
		return nil, err
	}
	out := map[int64]float64{}
	err = sqlitedb.VisitRows(rows, func(r sqlitedb.Scanner) error {
		var id int64
		var b []byte
		if err := r.Scan(&id, &b); err != nil {
			return err
		}
		if len(b) != len(v) {
			return fmt.Errorf("查询维度与索引不一致，请重建")
		}
		var score float64
		for i := 0; i < len(b); i += 4 {
			score += float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i:])) * math.Float32frombits(binary.LittleEndian.Uint32(v[i:])))
		}
		if old, ok := out[id]; !ok || score > old {
			out[id] = score
		}
		return nil
	})
	return out, err
}
