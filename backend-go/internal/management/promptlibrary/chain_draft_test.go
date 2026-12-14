package promptlibrary

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChainTemplates_SeedOnceAndKeepEdits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "prompts.db")
	store, err := Open(ctx, path)
	require.NoError(t, err)
	entries, err := store.ListChains(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	var product, promotion Chain
	for _, entry := range entries {
		require.True(t, entry.IsTemplate)
		switch len(entry.Nodes) {
		case 4:
			product = entry
		case 3:
			promotion = entry
		}
	}
	require.Len(t, product.Nodes, 4)
	require.Len(t, promotion.Nodes, 3)
	for _, entry := range []Chain{product, promotion} {
		n := entry.Nodes
		want := []ChainEdge{{n[0].ID, n[2].ID}, {n[1].ID, n[2].ID}}
		if len(n) == 4 {
			want = append(want, ChainEdge{n[2].ID, n[3].ID})
		}
		require.ElementsMatch(t, want, entry.Edges)
	}
	product.Name = "自定义方案"
	product.Nodes[0].Content = "我的想法"
	product.Edges = product.Edges[:2]
	draft := ChainDraft{ChainDraftRef: ChainDraftRef{ID: "edit"}, ChainID: product.ID, BaseRevision: product.UpdatedAt, Graph: product.ChainInput}
	draft.Graph.IsTemplate = false
	ref, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	updated, err := store.SaveChain(ctx, product.ID, product.UpdatedAt, product.ChainInput, &ref)
	require.NoError(t, err)
	require.True(t, updated.IsTemplate)
	require.Equal(t, product.ID, updated.ID)
	_, err = store.SaveChain(ctx, product.ID, product.UpdatedAt, product.ChainInput, nil)
	require.ErrorIs(t, err, ErrConflict)
	require.NoError(t, store.DeleteChain(ctx, promotion.ID, promotion.UpdatedAt, nil))
	require.NoError(t, store.Close())

	reopened, err := Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	entries, err = reopened.ListChains(ctx)
	require.NoError(t, err)
	require.Equal(t, []Chain{updated}, entries)
	drafts, err := reopened.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Empty(t, drafts)
	require.NoError(t, reopened.DeleteChain(ctx, updated.ID, updated.UpdatedAt, nil))
	require.NoError(t, seedChainTemplates(ctx, reopened.db))
	entries, err = reopened.ListChains(ctx)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestChainDraft_IncompleteGraphAndRevision(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	initial, err := store.ListChains(ctx)
	require.NoError(t, err)
	draft := ChainDraft{ChainDraftRef: ChainDraftRef{ID: "editing"}}
	first, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	_, err = store.SaveChainDraft(ctx, draft)
	require.ErrorIs(t, err, ErrConflict)
	draft.ChainDraftRef = first
	draft.Graph = ChainInput{
		Nodes: []ChainNode{{ID: "a", X: 40, Width: 460, Height: 312}, {ID: "b"}, {ID: "c"}, {ID: "d", Y: 170}},
		Edges: []ChainEdge{{"a", "c"}, {"a", "d"}, {"b", "c"}, {"b", "d"}},
	}
	second, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	require.Greater(t, second.UpdatedAt, first.UpdatedAt)
	_, err = store.SaveChainDraft(ctx, draft)
	require.ErrorIs(t, err, ErrConflict)
	require.ErrorIs(t, store.DeleteChainDraft(ctx, first.ID, first.UpdatedAt), ErrConflict)
	draft.ChainDraftRef = second
	for _, edge := range []ChainEdge{{"a", "a"}, {"a", "c"}, {"a", "missing"}} {
		bad := draft
		bad.Graph.Edges = append(bad.Graph.Edges, edge)
		_, err = store.SaveChainDraft(ctx, bad)
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, err = store.SaveChain(ctx, "", 0, draft.Graph, &second)
	require.ErrorIs(t, err, ErrInvalid)
	list, err := store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Equal(t, []ChainDraft{draft}, list)
	graph := draft.Graph
	graph.Name = "分支合并"
	for i := range graph.Nodes {
		graph.Nodes[i].Content = graph.Nodes[i].ID
	}
	_, err = store.SaveChain(ctx, "", 0, graph, &first)
	require.ErrorIs(t, err, ErrConflict)
	entries, err := store.ListChains(ctx)
	require.NoError(t, err)
	require.Equal(t, initial, entries)
	_, err = store.SaveChain(ctx, "", 0, graph, &second)
	require.NoError(t, err)
	list, err = store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Empty(t, list)
	_, err = store.SaveChainDraft(ctx, draft)
	require.ErrorIs(t, err, ErrConflict)
}

func TestChainNode_InvalidSize(t *testing.T) {
	for _, node := range []ChainNode{
		{Width: 223}, {Width: 2049}, {Height: 119}, {Height: 2049},
	} {
		node.ID, node.Content = "a", "内容"
		graph := ChainInput{Name: "记录", Nodes: []ChainNode{node}}
		require.ErrorIs(t, graph.validate(true), ErrInvalid)
		require.ErrorIs(t, graph.validate(false), ErrInvalid)
	}
}

func TestChainTemplate_IndependentSnapshot(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	initial, err := store.ListChains(ctx)
	require.NoError(t, err)
	graph := ChainInput{Name: "记录", Nodes: []ChainNode{{ID: "a", Content: "原文", Width: 512, Height: 360}}, Edges: []ChainEdge{}}
	record, err := store.SaveChain(ctx, "", 0, graph, nil)
	require.NoError(t, err)
	draft := ChainDraft{ChainDraftRef: ChainDraftRef{ID: "editing"}, ChainID: record.ID, BaseRevision: record.UpdatedAt, Graph: graph}
	ref, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	snapshot := graph
	snapshot.IsTemplate = true
	_, err = store.SaveChain(ctx, "", 0, snapshot, &ref)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = store.SaveChain(ctx, record.ID, record.UpdatedAt, snapshot, nil)
	require.ErrorIs(t, err, ErrInvalid)
	template, err := store.SaveChain(ctx, "", 0, snapshot, nil)
	require.NoError(t, err)
	_, err = store.SaveChain(ctx, template.ID, template.UpdatedAt, graph, nil)
	require.ErrorIs(t, err, ErrInvalid)
	entries, err := store.ListChains(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, append(initial, record, template), entries)
	require.NoError(t, store.DeleteChain(ctx, template.ID, template.UpdatedAt, nil))
	drafts, err := store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Len(t, drafts, 1)
	require.Equal(t, ref, drafts[0].ChainDraftRef)
	entries, err = store.ListChains(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, append(initial, record), entries)
}

func TestChainDraft_RecordConflictPreservesDraft(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	graph := ChainInput{Name: "记录", Nodes: []ChainNode{{ID: "a", Content: "原文"}}}
	original, err := store.SaveChain(ctx, "", 0, graph, nil)
	require.NoError(t, err)
	draft := ChainDraft{ChainDraftRef: ChainDraftRef{ID: "draft"}, ChainID: original.ID, BaseRevision: original.UpdatedAt, Graph: graph}
	ref, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	updated, err := store.SaveChain(ctx, original.ID, original.UpdatedAt, graph, nil)
	require.NoError(t, err)
	_, err = store.SaveChain(ctx, original.ID, original.UpdatedAt, graph, &ref)
	require.ErrorIs(t, err, ErrConflict)
	list, err := store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, ref, list[0].ChainDraftRef)
	require.NoError(t, store.DeleteChain(ctx, updated.ID, updated.UpdatedAt, &ref))
	list, err = store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Empty(t, list)
}
