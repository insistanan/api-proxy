package promptlibrary

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChainDraft_IncompleteGraphAndRevision(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	draft := ChainDraft{ChainDraftRef: ChainDraftRef{ID: "editing"}}
	first, err := store.SaveChainDraft(ctx, draft)
	require.NoError(t, err)
	_, err = store.SaveChainDraft(ctx, draft)
	require.ErrorIs(t, err, ErrConflict)
	draft.ChainDraftRef = first
	draft.Graph = ChainInput{
		Nodes: []ChainNode{{ID: "a", X: 40}, {ID: "b"}, {ID: "c"}, {ID: "d", Y: 170}},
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
	require.Empty(t, entries)
	_, err = store.SaveChain(ctx, "", 0, graph, &second)
	require.NoError(t, err)
	list, err = store.ListChainDrafts(ctx)
	require.NoError(t, err)
	require.Empty(t, list)
	_, err = store.SaveChainDraft(ctx, draft)
	require.ErrorIs(t, err, ErrConflict)
}

func TestChainDraft_TemplateConflictPreservesDraft(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	graph := ChainInput{Name: "模板", Nodes: []ChainNode{{ID: "a", Content: "原文"}}}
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
