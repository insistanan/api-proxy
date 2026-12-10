package modelcatalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTestRecords_PersistAndIsolateTargets(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tests.db")
	store, err := OpenTestStore(ctx, path)
	require.NoError(t, err)
	base := TestRecord{Protocol: "messages", ChannelID: "a", Model: "shared", Kind: "vision", Status: "passed"}
	records := []TestRecord{base, base, base, base, base}
	records[1].Protocol = "chat"
	records[2].ChannelID = "b"
	records[3].Effort = "high"
	records[4].Kind = "tools"
	for _, record := range records {
		if _, err := store.Save(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	base.Status = "failed"
	if _, err := store.Save(ctx, base); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, store.Close())
	reopened, err := OpenTestStore(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, reopened.Close())
	})
	got, err := reopened.List(ctx, "messages")
	require.False(t, err != nil || len(got) != 4, "重启后应保留四个独立记录: %+v, %v", got, err)
	for _, record := range got {
		want := "passed"
		if record.ChannelID == "a" && record.Effort == "" && record.Kind == "vision" {
			want = "failed"
		}
		require.False(t, record.Status != want || record.TestedAt <= 0, "结果被其他目标覆盖或缺少测试时间: %+v", record)
	}
	chat, err := reopened.List(ctx, "chat")
	require.False(t, err != nil || len(chat) != 1 || chat[0].Status != "passed", "协议记录串用: %+v, %v", chat, err)
}

func TestTestRecords_RejectInvalidAndReportStorageFailure(t *testing.T) {
	ctx := context.Background()
	store, err := OpenTestStore(ctx, filepath.Join(t.TempDir(), "tests.db"))
	require.NoError(t, err)
	base := TestRecord{Protocol: "chat", ChannelID: "a", Model: "m", Kind: "speed", Status: "passed"}
	bad := base
	bad.Telemetry = &TestTelemetry{TotalMs: -1}
	if _, err := store.Save(ctx, bad); !errors.Is(err, ErrInvalidTestRecord) {
		t.Fatalf("负计时应拒绝: %v", err)
	}
	require.NoError(t, store.Close())
	if _, err := store.Save(ctx, base); err == nil {
		t.Fatal("存储失败不得报告成功")
	}
}
