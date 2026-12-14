package promptlibrary

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type ChainDraftRef struct {
	ID        string `json:"id"`
	UpdatedAt int64  `json:"updatedAt"`
}

type ChainDraft struct {
	ChainDraftRef
	ChainID      string     `json:"chainId"`
	BaseRevision int64      `json:"baseRevision"`
	Graph        ChainInput `json:"graph"`
}

func (s *Store) ListChainDrafts(ctx context.Context) ([]ChainDraft, error) {
	return sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (ChainDraft, error) {
		var draft ChainDraft
		var graph []byte
		if err := row.Scan(&draft.ID, &draft.ChainID, &draft.BaseRevision, &graph, &draft.UpdatedAt); err != nil {
			return ChainDraft{}, err
		}
		if err := json.Unmarshal(graph, &draft.Graph); err != nil {
			return ChainDraft{}, fmt.Errorf("读取提示词链草稿: %w", err)
		}
		return draft, nil
	}, "SELECT id, chain_id, base_revision, graph, updated_at FROM prompt_chain_drafts ORDER BY updated_at DESC, id")
}

func (s *Store) SaveChainDraft(ctx context.Context, draft ChainDraft) (ChainDraftRef, error) {
	if !nodeID.MatchString(draft.ID) || draft.UpdatedAt < 0 || draft.BaseRevision < 0 ||
		(draft.ChainID == "") != (draft.BaseRevision == 0) || (draft.ChainID != "" && !nodeID.MatchString(draft.ChainID)) {
		return ChainDraftRef{}, fmt.Errorf("%w: 草稿标识或修订无效", ErrInvalid)
	}
	if err := draft.Graph.validate(true); err != nil {
		return ChainDraftRef{}, err
	}
	graph, err := json.Marshal(draft.Graph)
	if err != nil {
		return ChainDraftRef{}, err
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "PromptLibrary", func(tx *sql.Tx) (ChainDraftRef, error) {
		next := ChainDraftRef{ID: draft.ID, UpdatedAt: max(time.Now().UnixMilli(), draft.UpdatedAt+1)}
		var result sql.Result
		var err error
		if draft.UpdatedAt == 0 {
			result, err = tx.ExecContext(ctx, `INSERT INTO prompt_chain_drafts (id,chain_id,base_revision,graph,updated_at)
				VALUES (?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, draft.ID, draft.ChainID, draft.BaseRevision, string(graph), next.UpdatedAt)
		} else {
			result, err = tx.ExecContext(ctx, `UPDATE prompt_chain_drafts SET graph=?, updated_at=?
				WHERE id=? AND updated_at=? AND chain_id=? AND base_revision=?`, string(graph), next.UpdatedAt, draft.ID, draft.UpdatedAt, draft.ChainID, draft.BaseRevision)
		}
		return next, draftWriteResult(result, err)
	})
}

func draftWriteResult(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrConflict
	}
	return nil
}

func clearChainDraft(ctx context.Context, tx *sql.Tx, draft *ChainDraftRef, chainID string) error {
	if draft == nil {
		return nil
	}
	// 另存为可以从任意记录的草稿创建新记录，更新原记录时只清理自己的草稿。
	return draftWriteResult(tx.ExecContext(ctx, `DELETE FROM prompt_chain_drafts WHERE id=? AND updated_at=? AND (?='' OR chain_id=?)`,
		draft.ID, draft.UpdatedAt, chainID, chainID))
}

func (s *Store) DeleteChainDraft(ctx context.Context, id string, revision int64) error {
	return sqlitedb.WithWriteTx(ctx, s.db, "PromptLibrary", func(tx *sql.Tx) error {
		return clearChainDraft(ctx, tx, &ChainDraftRef{ID: id, UpdatedAt: revision}, "")
	})
}
