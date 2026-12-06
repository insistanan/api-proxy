package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInsightsStore_IsRegisteredForShutdown(t *testing.T) {
	ctx := context.Background()
	a := &app{}
	t.Cleanup(func() { require.NoError(t, a.shutdown()) })
	require.NoError(t, a.initInsightsStore(ctx, filepath.Join(t.TempDir(), "insights.db")))
	require.NotNil(t, a.insightsStore)
	_, err := a.insightsStore.ExtractCursor(ctx)
	require.NoError(t, err)
	require.NoError(t, a.shutdown())
	_, err = a.insightsStore.ExtractCursor(ctx)
	require.Error(t, err, "停机应关闭素材库连接")
}

func TestInsightsStore_OpenFailureDoesNotPublishStore(t *testing.T) {
	a := &app{}
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("file"), 0600))
	err := a.initInsightsStore(context.Background(), filepath.Join(blocker, "insights.db"))
	require.ErrorContains(t, err, "初始化对话素材存储失败")
	require.Nil(t, a.insightsStore)
	require.Empty(t, a.cleanups)
}
