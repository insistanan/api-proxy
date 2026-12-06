package usageledger

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

func TestCredits_KeepaliveFlagAndReplayBoundary(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Enable(ctx, time.UTC, start); err != nil {
		t.Fatal(err)
	}
	facts := []tokenusage.Fact{
		{AttemptID: "keepalive", At: start, Protocol: "cache_keepalive/messages", Source: tokenusage.SourceUpstream, Input: 50},
		{AttemptID: "ordinary", At: start.Add(time.Minute), Protocol: "messages", Source: tokenusage.SourceUpstream, Input: 50},
		{AttemptID: "late", At: start.Add(-time.Minute), Protocol: "cacheXkeepalive/messages", Source: tokenusage.SourceUpstream, Input: 50},
	}
	if err := store.flush(ctx, time.UTC, facts, nil, start.Add(2*time.Minute), false, false); err != nil {
		t.Fatal(err)
	}
	credits, err := store.Credits(ctx, 0)
	if err != nil || len(credits) != 3 {
		t.Fatalf("%+v %v", credits, err)
	}
	if !credits[0].Keepalive || credits[1].Keepalive || credits[2].Keepalive || credits[0].Tokens != 50 {
		t.Fatalf("保活标记或成长口径错误: %+v", credits)
	}
	cursor, at, err := store.GrowthReplayBoundary(ctx)
	if err != nil || cursor != credits[2].Cursor || at != facts[1].At.UnixMilli() {
		t.Fatalf("历史边界丢失迟到游标: %d %d %v", cursor, at, err)
	}
}
