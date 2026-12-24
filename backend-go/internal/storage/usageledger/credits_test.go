package usageledger

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCredits_KeepaliveFlagAndReplayBoundary(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, store.Close())
	})
	require.NoError(t, store.Enable(ctx, time.UTC, start))
	facts := []tokenusage.Fact{
		{AttemptID: "keepalive", At: start, Protocol: "cache_keepalive/messages", Source: tokenusage.SourceUpstream, Input: 50},
		{AttemptID: "ordinary", At: start.Add(time.Minute), Protocol: "messages", Source: tokenusage.SourceUpstream, Input: 50},
		{AttemptID: "late", At: start.Add(-time.Minute), Protocol: "cacheXkeepalive/messages", Source: tokenusage.SourceUpstream, Input: 50},
	}
	require.NoError(t, store.flush(ctx, time.UTC, facts, nil, start.Add(2*time.Minute), false, false))
	credits, err := store.Credits(ctx, 0)
	require.False(t, err != nil || len(credits) != 3, "%+v %v", credits, err)
	require.False(t, !credits[0].Keepalive || credits[1].Keepalive || credits[2].Keepalive || credits[0].Tokens != 50, "保活标记或成长口径错误: %+v", credits)
	cursor, at, err := store.GrowthReplayBoundary(ctx)
	require.False(t, err != nil || cursor != credits[2].Cursor || at != facts[1].At.UnixMilli(), "历史边界丢失迟到游标: %d %d %v", cursor, at, err)
}
