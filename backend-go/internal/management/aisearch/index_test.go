package aisearch

import (
	"context"
	"errors"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

// 合成向量仅用于验证索引隔离、增量更新和事务提交，不衡量检索模型质量。
func TestIndexLifecycle(t *testing.T) {
	ctx := context.Background()
	calls := 0
	fail := false
	s, err := Open(filepath.Join(t.TempDir(), "search.db"), func(_ context.Context, src Source, texts []string, query bool) ([][]float32, error) {
		if fail {
			return nil, errors.New("test vector failure")
		}
		out := make([][]float32, len(texts))
		for i := range texts {
			out[i] = []float32{1, 2}
			if !query {
				calls++
			}
		}
		return out, nil
	})
	require.NoError(t, err)
	defer s.Close()
	a := Source{Channel: "a", Model: "same"}
	b := Source{Channel: "b", Model: "same"}
	doc := Item{ID: "local", Title: "code-review", Content: "审查重复代码"}
	copy := doc
	copy.ID = "agent"
	syncDocs := func(items ...Item) { _, err := s.Sync(ctx, "Skills", items, false); require.NoError(t, err) }
	build := func(src Source, force bool) error { return s.Build(ctx, src, force, func(int, int) {}) }
	search := func(q string) []string {
		res, e := s.Rank(ctx, Request{Scope: "Skills", Query: q, Mode: "keyword"}, nil, nil)
		require.NoError(t, e)
		return res.SelectedIDs
	}
	syncDocs(doc, copy)
	require.ElementsMatch(t, []string{"local", "agent"}, search("审查"))
	require.NoError(t, build(a, false))
	require.NoError(t, build(b, false))
	require.Equal(t, 2, calls)
	syncDocs(copy)
	require.NoError(t, build(a, false))
	require.Equal(t, 2, calls)
	require.Equal(t, []string{"agent"}, search("code-review"))
	copy.Content = "评估架构"
	syncDocs(copy, Item{ID: "more", Title: "teach"})
	require.Empty(t, search("重复"))
	require.NoError(t, build(a, false))
	require.Equal(t, 4, calls)
	missing, err := s.Missing(ctx, b.Key())
	require.NoError(t, err)
	require.True(t, missing)
	require.NoError(t, build(b, false))
	require.NoError(t, build(a, false))
	require.Equal(t, 6, calls)
	fail = true
	require.Error(t, build(a, true))
	_, idx, err := s.Overview(ctx)
	require.NoError(t, err)
	require.Len(t, idx, 2)
	for _, i := range idx {
		require.Equal(t, 2, i.Count)
		require.Equal(t, 2, i.Dimensions)
	}
	require.NoError(t, s.Delete(ctx, a.Key()))
	require.Equal(t, []string{"agent"}, search("架构"))
	syncDocs()
	_, idx, err = s.Overview(ctx)
	require.NoError(t, err)
	require.Len(t, idx, 1)
	require.Equal(t, 0, idx[0].Count)
	require.Equal(t, b.Key(), idx[0].Key)
}

func TestChangeDuringBuild(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "search.db"), nil)
	require.NoError(t, err)
	defer s.Close()
	a := Source{Channel: "test", Model: "synthetic"}
	unchanged := Item{ID: "1", Title: "未完成"}
	deleted := Item{ID: "2", Title: "待删除"}
	added := Item{ID: "3", Title: "架构评估"}
	_, err = s.Sync(ctx, "Skills", []Item{unchanged, deleted}, false)
	require.NoError(t, err)
	var ids []int64
	s.Embed = func(context.Context, Source, []string, bool) ([][]float32, error) {
		var e error
		ids, e = s.Sync(ctx, "Skills", []Item{unchanged, added}, false)
		return [][]float32{{1}, {1}}, e
	}
	require.NoError(t, s.Build(ctx, a, true, func(int, int) {}))
	_, idx, err := s.Overview(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, idx[0].Count)
	require.Len(t, ids, 1)
	s.Embed = func(_ context.Context, _ Source, texts []string, _ bool) ([][]float32, error) {
		require.Len(t, texts, 1)
		require.Contains(t, texts[0], added.Title)
		return [][]float32{{1}}, nil
	}
	require.NoError(t, s.Build(ctx, a, false, func(int, int) {}, ids...))
	req := Request{Scope: "Skills", Query: "架构", Mode: "deep", Candidates: []string{"3"}}
	res, err := s.Rank(ctx, req, nil, func(_ context.Context, _, input string) (string, error) {
		require.Contains(t, input, added.Title)
		require.NotContains(t, input, unchanged.Title)
		return `{"selected":[{"id":1,"reason":"匹配标题"}]}`, nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"3"}, res.SelectedIDs)
	_, err = s.Rank(ctx, req, nil, func(context.Context, string, string) (string, error) { return "[]", nil })
	require.Error(t, err)
}

func TestRefine_ModelOutput(t *testing.T) {
	parse := func(answer string) ([]choice, error) {
		return refine(context.Background(), "提示词", []document{{}, {}}, func(context.Context, string, string) (string, error) {
			return answer, nil
		})
	}
	const result = `{"selected":[{"id":2,"reason":"更贴合"}]}`
	for _, answer := range []string{result, "文档匹配结果如下\n" + result, "说明\n```json\n" + result + "\n```\n以上为结果。"} {
		got, err := parse(answer)
		require.NoError(t, err)
		require.Equal(t, []choice{{ID: 2, Reason: "更贴合"}}, got)
	}
	got, err := parse(`{"selected":[]}`)
	require.NoError(t, err)
	require.Empty(t, got)
	for _, answer := range []string{
		"文档原文", result + result, "[" + result + "]", `{"selected":`, `{"selected":null}`,
		`{"selected":[{"id":3,"reason":"越界"}]}`, `{"selected":[{"id":1,"reason":" "}]}`,
		`{"selected":[{"id":1,"reason":"匹配"},{"id":1,"reason":"重复"}]}`,
	} {
		_, err := parse(answer)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "文档原文")
		require.NotContains(t, err.Error(), "invalid character")
	}
}
