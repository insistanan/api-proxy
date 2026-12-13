package ai

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/management/aisearch"
	"insistanan/api-proxy/internal/management/localembed"
)

// 使用合成向量和测试目录验证调度，不启动实际推理进程。
func TestAutoIndexDoesNotReplayCancelledWork(t *testing.T) {
	root := t.TempDir()
	local := localembed.New(root)
	models, err := local.Models()
	require.NoError(t, err)
	model := models[0]
	dir := filepath.Join(root, model.ID)
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ready"), []byte(model.Revision), 0600))
	ctx := context.Background()
	docs := []aisearch.Item{{ID: "one", Title: "旧稿"}}
	started := make(chan struct{})
	calls := 0
	store, err := aisearch.Open(filepath.Join(root, "test.db"), func(ctx context.Context, _ aisearch.Source, texts []string, _ bool) ([][]float32, error) {
		calls++
		if calls == 1 {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if len(texts) != 1 || texts[0] != "新稿" {
			return nil, os.ErrInvalid
		}
		return [][]float32{append([]float32{1}, make([]float32, model.Dimensions-1)...)}, nil
	})
	require.NoError(t, err)
	s := &Service{store: store, local: local, load: func(context.Context, string) ([]aisearch.Item, error) { return docs, nil }}
	defer s.Close()
	require.NoError(t, s.update(ctx, "Skills", nil))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("未调度向量任务")
	}
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	require.Equal(t, "已取消", s.job.Stage)
	require.NoError(t, s.update(ctx, "Skills", nil))
	s.wg.Wait()
	require.Equal(t, 1, calls)
	docs = append(docs, aisearch.Item{ID: "two", Title: "新稿"})
	require.NoError(t, s.update(ctx, "Skills", nil))
	s.wg.Wait()
	require.Empty(t, s.job.Error)
	require.Equal(t, 2, calls)
	_, indexes, err := store.Overview(ctx)
	require.NoError(t, err)
	require.Len(t, indexes, 1)
	require.Equal(t, 1, indexes[0].Count)
	docs = nil
	s.Changed("Skills")
	s.wg.Wait()
	_, indexes, err = store.Overview(ctx)
	require.NoError(t, err)
	require.Zero(t, indexes[0].Count)
	require.Equal(t, 2, calls)
}
