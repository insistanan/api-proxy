package promptlibrary

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "prompts.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

func TestLibrary_PersistenceAndRevision(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "prompts.db")
	store, err := Open(ctx, path)
	require.NoError(t, err)
	entry, err := store.Create(ctx, Input{Title: " 审查 ", Content: "  保留格式\n中文 🌲", Tags: []string{" Go ", "Go"}})
	require.NoError(t, err)
	require.Equal(t, "审查", entry.Title)
	require.Equal(t, []string{"Go"}, entry.Tags)
	require.NoError(t, store.Close())
	store, err = Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	entries, err := store.List(ctx)
	require.NoError(t, err)
	require.Equal(t, []Entry{entry}, entries)
	input := entry.Input
	input.Pinned = true
	updated, err := store.Update(ctx, entry.ID, entry.UpdatedAt, input)
	require.NoError(t, err)
	require.Greater(t, updated.UpdatedAt, entry.UpdatedAt)
	require.Equal(t, entry.CreatedAt, updated.CreatedAt)
	_, err = store.Update(ctx, entry.ID, entry.UpdatedAt, input)
	require.ErrorIs(t, err, ErrConflict)
	require.ErrorIs(t, store.Delete(ctx, entry.ID, entry.UpdatedAt), ErrConflict)
	require.NoError(t, store.Delete(ctx, updated.ID, updated.UpdatedAt))
	entries, err = store.List(ctx)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.ErrorIs(t, store.Delete(ctx, updated.ID, updated.UpdatedAt), ErrNotFound)
	_, err = store.Update(ctx, updated.ID, updated.UpdatedAt, input)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestImport_AtomicAndDeduplicated(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	input := Input{Title: "翻译", Content: "请翻译", Tags: []string{"中文"}}
	_, err := store.Import(ctx, []Input{input, {Title: "置顶", Content: "正文", Pinned: true}})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = store.Import(ctx, []Input{input, {Title: "无正文"}})
	require.ErrorIs(t, err, ErrInvalid)
	entries, err := store.List(ctx)
	require.NoError(t, err)
	require.Empty(t, entries)
	result, err := store.Import(ctx, []Input{input, input, {Title: "翻译", Content: "请翻译成英文"}})
	require.NoError(t, err)
	require.Equal(t, 2, result.Added)
	require.Equal(t, 1, result.Skipped)
	require.False(t, result.Entries[0].Pinned)
	require.Equal(t, input.Tags, result.Entries[0].Tags)
	result, err = store.Import(ctx, []Input{input})
	require.NoError(t, err)
	require.Zero(t, result.Added)
	require.Equal(t, 1, result.Skipped)
}

func TestImport_ConcurrentDuplicates(t *testing.T) {
	store := testStore(t)
	var wg sync.WaitGroup
	results := make(chan ImportResult, 2)
	errors := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			result, err := store.Import(context.Background(), []Input{{Title: "共享", Content: "内容"}})
			results <- result
			errors <- err
		})
	}
	wg.Wait()
	first, second := <-results, <-results
	require.NoError(t, <-errors)
	require.NoError(t, <-errors)
	require.Equal(t, 1, first.Added+second.Added)
	require.Equal(t, 1, first.Skipped+second.Skipped)
}

func TestLibrary_Validation(t *testing.T) {
	store := testStore(t)
	for _, input := range []Input{
		{Content: "正文"}, {Title: "标题"}, {Title: "坏\n标题", Content: "正文"},
		{Title: "标题", Content: strings.Repeat("a", MaxContentBytes+1)},
		{Title: "标题", Content: "正文", Tags: []string{""}},
		{Title: "标题", Content: "正文", Tags: []string{strings.Repeat("标", 41)}},
	} {
		_, err := store.Create(context.Background(), input)
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, err := store.Import(context.Background(), make([]Input, MaxImport+1))
	require.ErrorIs(t, err, ErrInvalid)
	_, err = store.Import(context.Background(), nil)
	require.ErrorIs(t, err, ErrInvalid)
	large := make([]Input, 129)
	for i := range large {
		large[i] = Input{Title: "正文", Content: strings.Repeat("a", MaxContentBytes)}
	}
	_, err = store.Import(context.Background(), large)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestLibrary_PinnedFirst(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	pinned, err := store.Create(ctx, Input{Title: "置顶", Content: "正文", Pinned: true})
	require.NoError(t, err)
	_, err = store.Create(ctx, Input{Title: "普通", Content: "正文"})
	require.NoError(t, err)
	entries, err := store.List(ctx)
	require.NoError(t, err)
	require.Equal(t, pinned.ID, entries[0].ID)
}

// 置顶是优先级标记而非唯一状态：多条置顶共存，全部排在未标记之前，组内按更新时间倒序。
func TestLibrary_MultiplePinnedKeepOrder(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	for _, input := range []Input{
		{Title: "置顶旧", Content: "正文", Pinned: true},
		{Title: "普通", Content: "正文"},
	} {
		_, err := store.Create(ctx, input)
		require.NoError(t, err)
	}
	newer, err := store.Create(ctx, Input{Title: "置顶新", Content: "正文", Pinned: true})
	require.NoError(t, err)
	// 同一毫秒内创建时修订号相同，显式更新一次保证它比“置顶旧”更新。
	newer, err = store.Update(ctx, newer.ID, newer.UpdatedAt, newer.Input)
	require.NoError(t, err)
	entries, err := store.List(ctx)
	require.NoError(t, err)
	titles := make([]string, len(entries))
	for i, entry := range entries {
		titles[i] = entry.Title
	}
	require.Equal(t, []string{"置顶新", "置顶旧", "普通"}, titles)
	require.False(t, entries[2].Pinned)
}
