package aisearch

import (
	"context"
	"errors"
	"fmt"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"strconv"
	"strings"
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
	req := Request{Scope: "Skills", Query: "架构", Mode: "expand", Candidates: []string{"1"}}
	res, err := s.Rank(ctx, req, nil, func(_ context.Context, _, input string) (string, error) {
		require.Contains(t, input, added.Title)
		require.NotContains(t, input, "1|"+unchanged.Title)
		return `{"selected":[{"id":1,"reason":"匹配架构评估"}]}`, nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"1", "3"}, res.SelectedIDs)
	require.Equal(t, "匹配架构评估", res.Reasons["3"])
	_, err = s.Rank(ctx, req, nil, func(context.Context, string, string) (string, error) { return "[]", nil })
	require.Error(t, err)
}

func TestSmartSearch_FunnelAndIntent(t *testing.T) {
	ctx := context.Background()

	t.Run("BM25满10条直接止步不调用向量和大模型", func(t *testing.T) {
		embedCalls := 0
		llmCalls := 0
		s, err := Open(filepath.Join(t.TempDir(), "search.db"), func(_ context.Context, _ Source, texts []string, _ bool) ([][]float32, error) {
			embedCalls++
			out := make([][]float32, len(texts))
			for i := range texts {
				out[i] = []float32{1, 0}
			}
			return out, nil
		})
		require.NoError(t, err)
		defer s.Close()

		items := make([]Item, 0, 12)
		for i := range 12 {
			items = append(items, Item{
				ID:      "p:react-" + string(rune('a'+i)),
				Title:   "react-" + string(rune('a'+i)),
				Content: "React 组件开发辅助技能",
			})
		}
		_, err = s.Sync(ctx, "Skills", items, false)
		require.NoError(t, err)
		src := Source{Channel: "local", Name: "本地", Model: "all-MiniLM-L6-v2"}
		require.NoError(t, s.Build(ctx, src, false, func(int, int) {}))
		embedCalls = 0

		res, err := s.Rank(ctx, Request{Scope: "Skills", Query: "react", Mode: "smart", Expand: true}, &src, func(context.Context, string, string) (string, error) {
			llmCalls++
			return `{"selected":[]}`, nil
		})
		require.NoError(t, err)
		require.Equal(t, 10, res.DocCount)
		require.Len(t, res.SelectedIDs, 10)
		require.False(t, res.CanExpand)
		require.Zero(t, embedCalls)
		require.Zero(t, llmCalls)
	})

	t.Run("自然语言意图清洗且无向量索引时跳过向量并由大模型召回无字面词汇技能", func(t *testing.T) {
		embedCalls := 0
		llmCalls := 0
		s, err := Open(filepath.Join(t.TempDir(), "search.db"), func(_ context.Context, _ Source, texts []string, _ bool) ([][]float32, error) {
			embedCalls++
			out := make([][]float32, len(texts))
			for i := range texts {
				out[i] = []float32{1, 0}
			}
			return out, nil
		})
		require.NoError(t, err)
		defer s.Close()

		items := []Item{
			{ID: "p:ffmpeg-media", Title: "ffmpeg-media", Content: "Media transcoding, trimming, clipping and subtitle muxing"},
			{ID: "p:remotion-studio", Title: "remotion-studio", Content: "Programmatic motion graphics and movie rendering with React"},
			{ID: "p:git-commit", Title: "git-commit", Content: "Use this skill when writing commit messages，能够帮助规范提交"},
			{ID: "p:sql-tuning", Title: "sql-tuning", Content: "Use this skill for SQL indexing，能够优化查询"},
			{ID: "p:doc-writer", Title: "doc-writer", Content: "Use this skill to organize markdown docs，能够整理文档"},
			{ID: "p:api-lint", Title: "api-lint", Content: "Use this skill for OpenAPI checks，能够检查接口"},
		}
		_, err = s.Sync(ctx, "Skills", items, false)
		require.NoError(t, err)

		// 故意不建向量索引：验证“没有向量索引就不干”，且不产生 warning。
		unbuiltSrc := Source{Channel: "local", Name: "本地", Model: "multilingual-e5-small"}
		res, err := s.Rank(ctx, Request{Scope: "Skills", Query: "我想要能够剪视频的skill", Mode: "smart", Expand: true}, &unbuiltSrc, func(_ context.Context, _, input string) (string, error) {
			llmCalls++
			id1 := catalogRowID(t, input, "ffmpeg-media")
			id2 := catalogRowID(t, input, "remotion-studio")
			return fmt.Sprintf(`{"selected":[{"id":%d,"reason":"支持裁剪拼接音视频"},{"id":%d,"reason":"支持编程式剪辑渲染影片"}]}`, id1, id2), nil
		})
		require.NoError(t, err)
		require.Zero(t, embedCalls)
		require.Equal(t, 1, llmCalls)
		require.Empty(t, res.Warning)
		require.Equal(t, 2, res.DocCount)
		require.Equal(t, []string{"p:ffmpeg-media", "p:remotion-studio"}, res.SelectedIDs)
		require.Equal(t, "支持裁剪拼接音视频", res.Reasons["p:ffmpeg-media"])
	})

	t.Run("BM25不足10条时向量按阈值补充再由大模型从剩余候选补全且不重复", func(t *testing.T) {
		vectors := map[string][]float32{
			"draw-direct": {1, 0},
			"svg-studio":  {0.96, 0.28},
			"canvas-art":  {0.92, 0.39},
			"mermaid-ui":  {0.1, 0.99},
			"excalidraw":  {0.05, 0.99},
			"sql-helper":  {0, 1},
			"log-parser":  {0, 1},
		}
		s, err := Open(filepath.Join(t.TempDir(), "search.db"), func(_ context.Context, _ Source, texts []string, query bool) ([][]float32, error) {
			if query {
				return [][]float32{{1, 0}}, nil
			}
			out := make([][]float32, len(texts))
			for i, text := range texts {
				for key, vec := range vectors {
					if len(text) >= len(key) && text[:len(key)] == key {
						out[i] = vec
						break
					}
				}
				if out[i] == nil {
					out[i] = []float32{0, 1}
				}
			}
			return out, nil
		})
		require.NoError(t, err)
		defer s.Close()

		items := []Item{
			{ID: "p:draw-direct", Title: "draw-direct", Content: "画图快捷助手"},
			{ID: "p:svg-studio", Title: "svg-studio", Content: "矢量图形制作"},
			{ID: "p:canvas-art", Title: "canvas-art", Content: "自由画布创作"},
			{ID: "p:mermaid-ui", Title: "mermaid-ui", Content: "流程图与时序图"},
			{ID: "p:excalidraw", Title: "excalidraw", Content: "手绘白板草图"},
			{ID: "p:sql-helper", Title: "sql-helper", Content: "数据库查询"},
			{ID: "p:log-parser", Title: "log-parser", Content: "日志解析"},
		}
		_, err = s.Sync(ctx, "Skills", items, false)
		require.NoError(t, err)
		src := Source{Channel: "local", Name: "本地", Model: "all-MiniLM-L6-v2"}
		require.NoError(t, s.Build(ctx, src, false, func(int, int) {}))

		dummyCall := func(context.Context, string, string) (string, error) { return `{"selected":[]}`, nil }
		step1, err := s.Rank(ctx, Request{Scope: "Skills", Query: "画图", Mode: "smart"}, &src, dummyCall)
		require.NoError(t, err)
		require.True(t, step1.Semantic)
		require.True(t, step1.CanExpand)
		require.Equal(t, 3, step1.DocCount)
		require.Equal(t, []string{"p:draw-direct", "p:svg-studio", "p:canvas-art"}, step1.SelectedIDs)

		step2, err := s.Rank(ctx, Request{Scope: "Skills", Query: "画图", Mode: "expand", Candidates: step1.SelectedIDs}, nil, func(_ context.Context, _, input string) (string, error) {
			require.NotContains(t, input, "|draw-direct|")
			require.NotContains(t, input, "|svg-studio|")
			require.NotContains(t, input, "|canvas-art|")
			id1 := catalogRowID(t, input, "mermaid-ui")
			id2 := catalogRowID(t, input, "excalidraw")
			return fmt.Sprintf(`{"selected":[{"id":%d,"reason":"可绘制流程图"},{"id":%d,"reason":"支持手绘白板"}]}`, id1, id2), nil
		})
		require.NoError(t, err)
		require.Equal(t, 5, step2.DocCount)
		require.Equal(t, []string{"p:draw-direct", "p:svg-studio", "p:canvas-art", "p:mermaid-ui", "p:excalidraw"}, step2.SelectedIDs)
		require.Equal(t, "可绘制流程图", step2.Reasons["p:mermaid-ui"])
		require.Equal(t, "支持手绘白板", step2.Reasons["p:excalidraw"])
	})

	t.Run("LocalOnly跳过远程向量渠道", func(t *testing.T) {
		embedCalls := 0
		s, err := Open(filepath.Join(t.TempDir(), "search.db"), func(_ context.Context, _ Source, texts []string, _ bool) ([][]float32, error) {
			embedCalls++
			out := make([][]float32, len(texts))
			for i := range texts {
				out[i] = []float32{1, 0}
			}
			return out, nil
		})
		require.NoError(t, err)
		defer s.Close()
		_, err = s.Sync(ctx, "Skills", []Item{{ID: "p:demo", Title: "demo", Content: "测试"}}, false)
		require.NoError(t, err)
		remote := Source{Channel: "ch-remote", Name: "远程", Model: "text-embedding-3-small"}
		require.NoError(t, s.Build(ctx, remote, false, func(int, int) {}))
		embedCalls = 0

		res, err := s.Rank(ctx, Request{Scope: "Skills", Query: "其他主题", Mode: "smart", LocalOnly: true}, &remote, nil)
		require.NoError(t, err)
		require.Zero(t, embedCalls)
		require.False(t, res.Semantic)
	})
}

func TestParseSelection_ModelOutput(t *testing.T) {
	parse := func(answer string, limit int) ([]choice, error) {
		return parseSelection(answer, 2, limit)
	}
	const result = `{"selected":[{"id":2,"reason":"更贴合"}]}`
	for _, answer := range []string{result, "文档匹配结果如下\n" + result, "说明\n```json\n" + result + "\n```\n以上为结果。"} {
		got, err := parse(answer, 10)
		require.NoError(t, err)
		require.Equal(t, []choice{{ID: 2, Reason: "更贴合"}}, got)
	}
	got, err := parse(`{"selected":[]}`, 10)
	require.NoError(t, err)
	require.Empty(t, got)
	got, err = parse(`{"selected":[{"id":2,"reason":"第一"},{"id":1,"reason":"第二"}]}`, 1)
	require.NoError(t, err)
	require.Equal(t, []choice{{ID: 2, Reason: "第一"}}, got)
	for _, answer := range []string{
		"文档原文", result + result, "[" + result + "]", `{"selected":`, `{"selected":null}`,
		`{"selected":[{"id":3,"reason":"越界"}]}`, `{"selected":[{"id":1,"reason":" "}]}`,
		`{"selected":[{"id":1,"reason":"匹配"},{"id":1,"reason":"重复"}]}`,
	} {
		_, err := parse(answer, 10)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "文档原文")
		require.NotContains(t, err.Error(), "invalid character")
	}
}

func catalogRowID(t *testing.T, input, title string) int {
	t.Helper()
	for line := range strings.SplitSeq(input, "\n") {
		parts := strings.Split(line, "|")
		if len(parts) >= 2 && parts[1] == title {
			id, err := strconv.Atoi(parts[0])
			require.NoError(t, err)
			return id
		}
	}
	t.Fatalf("目录中未找到 %q:\n%s", title, input)
	return 0
}
