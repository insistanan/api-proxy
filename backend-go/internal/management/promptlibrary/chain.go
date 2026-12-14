package promptlibrary

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type ChainNode struct {
	ID      string  `json:"id"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Title   string  `json:"title"`
	Content string  `json:"content"`
	Width   int     `json:"width,omitempty"`
	Height  int     `json:"height,omitempty"`
}

type ChainEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type ChainInput struct {
	Name       string      `json:"name"`
	Nodes      []ChainNode `json:"nodes"`
	Edges      []ChainEdge `json:"edges"`
	IsTemplate bool        `json:"isTemplate,omitempty"`
}

type Chain struct {
	ChainInput
	ID        string `json:"id"`
	UpdatedAt int64  `json:"updatedAt"`
}

var nodeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (input *ChainInput) validate(draft bool) error {
	if draft && input.IsTemplate {
		return fmt.Errorf("%w: 模板不能作为草稿保存", ErrInvalid)
	}
	if !draft {
		input.Name = strings.TrimSpace(input.Name)
	}
	if (!draft && input.Name == "") || utf8.RuneCountInString(input.Name) > 200 || strings.ContainsAny(input.Name, "\r\n\x00") {
		return fmt.Errorf("%w: 提示词链名称须为 1–200 个字符且不能含换行或空字符", ErrInvalid)
	}
	if input.Nodes == nil && draft {
		input.Nodes = []ChainNode{}
	}
	if (!draft && len(input.Nodes) == 0) || len(input.Nodes) > 200 || len(input.Edges) > 1000 {
		return fmt.Errorf("%w: 每条提示词链须有 1–200 个节点，最多 1000 条连线", ErrInvalid)
	}
	ids := make(map[string]bool, len(input.Nodes))
	for i, n := range input.Nodes {
		if (n.Width != 0 && (n.Width < 224 || n.Width > 2048)) || (n.Height != 0 && (n.Height < 120 || n.Height > 2048)) {
			return fmt.Errorf("%w: 节点 %d 的宽度须为 224–2048，高度须为 120–2048", ErrInvalid, i+1)
		}
		if !nodeID.MatchString(n.ID) || ids[n.ID] {
			return fmt.Errorf("%w: 节点标识无效或重复", ErrInvalid)
		}
		ids[n.ID] = true
		if utf8.RuneCountInString(n.Title) > 200 || strings.ContainsAny(n.Title, "\r\n\x00") {
			return fmt.Errorf("%w: 节点 %d 的标题不能超过 200 个字符或包含换行、空字符", ErrInvalid, i+1)
		}
		if (!draft && strings.TrimSpace(n.Content) == "") || len(n.Content) > MaxContentBytes || strings.ContainsRune(n.Content, 0) {
			return fmt.Errorf("%w: 节点 %d 的内容不能为空、包含空字符或超过 64 KiB", ErrInvalid, i+1)
		}
	}
	if input.Edges == nil {
		input.Edges = []ChainEdge{}
	}
	seen := make(map[ChainEdge]bool, len(input.Edges))
	for _, e := range input.Edges {
		if e.Source == e.Target || !ids[e.Source] || !ids[e.Target] || seen[e] {
			return fmt.Errorf("%w: 连线须指向另一个已有节点，且不能重复", ErrInvalid)
		}
		seen[e] = true
	}
	return nil
}

func (s *Store) ListChains(ctx context.Context) ([]Chain, error) {
	return sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (Chain, error) {
		var chain Chain
		var graph []byte
		if err := row.Scan(&chain.ID, &graph, &chain.UpdatedAt); err != nil {
			return Chain{}, err
		}
		if err := json.Unmarshal(graph, &chain.ChainInput); err != nil {
			return Chain{}, fmt.Errorf("读取提示词链: %w", err)
		}
		return chain, nil
	}, "SELECT id, graph, updated_at FROM prompt_chains ORDER BY updated_at DESC, id")
}

func checkChain(ctx context.Context, tx *sql.Tx, id string, revision int64, expectedTemplate *bool) error {
	var current int64
	var isTemplate bool
	err := tx.QueryRowContext(ctx, `SELECT updated_at, COALESCE(json_extract(graph, '$.isTemplate'), 0)
		FROM prompt_chains WHERE id=?`, id).Scan(&current, &isTemplate)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if current != revision {
		return ErrConflict
	}
	if expectedTemplate != nil && isTemplate != *expectedTemplate {
		return fmt.Errorf("%w: 记录和模板不能互相覆盖", ErrInvalid)
	}
	return nil
}

func insertChain(ctx context.Context, tx *sql.Tx, input ChainInput, graph []byte) (Chain, error) {
	entry := Chain{ChainInput: input, ID: rand.Text(), UpdatedAt: time.Now().UnixMilli()}
	_, err := tx.ExecContext(ctx, "INSERT INTO prompt_chains (id,graph,updated_at) VALUES (?,?,?)", entry.ID, string(graph), entry.UpdatedAt)
	return entry, err
}

func (s *Store) SaveChain(ctx context.Context, id string, revision int64, input ChainInput, draft *ChainDraftRef) (Chain, error) {
	if input.IsTemplate && id == "" && draft != nil {
		return Chain{}, fmt.Errorf("%w: 新建模板不能清除记录草稿", ErrInvalid)
	}
	if err := input.validate(false); err != nil {
		return Chain{}, err
	}
	graph, err := json.Marshal(input)
	if err != nil {
		return Chain{}, err
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "PromptLibrary", func(tx *sql.Tx) (Chain, error) {
		if err := clearChainDraft(ctx, tx, draft, id); err != nil {
			return Chain{}, err
		}
		if id == "" {
			return insertChain(ctx, tx, input, graph)
		}
		if err := checkChain(ctx, tx, id, revision, &input.IsTemplate); err != nil {
			return Chain{}, err
		}
		entry := Chain{ChainInput: input, ID: id, UpdatedAt: max(time.Now().UnixMilli(), revision+1)}
		_, err := tx.ExecContext(ctx, "UPDATE prompt_chains SET graph=?, updated_at=? WHERE id=?", string(graph), entry.UpdatedAt, id)
		return entry, err
	})
}

func (s *Store) DeleteChain(ctx context.Context, id string, revision int64, draft *ChainDraftRef) error {
	return sqlitedb.WithWriteTx(ctx, s.db, "PromptLibrary", func(tx *sql.Tx) error {
		if err := checkChain(ctx, tx, id, revision, nil); err != nil {
			return err
		}
		if err := clearChainDraft(ctx, tx, draft, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM prompt_chains WHERE id=?", id)
		return err
	})
}
