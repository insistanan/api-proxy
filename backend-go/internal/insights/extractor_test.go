package insights

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type extractionFixture struct {
	batch ExtractBatch
	err   error
	reply string
}

func (f extractionFixture) ReadBatch(context.Context, ExtractCursor, time.Time) (ExtractBatch, error) {
	return f.batch, f.err
}

func (f extractionFixture) ReadReply(context.Context, string) (string, error) {
	return f.reply, nil
}

func TestExtractor_PersistsBatchCompletesIdleSessionAndReportsStatus(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Now()
	at := now.Add(-4 * time.Hour).UnixMilli()
	request := ExtractedRequest{RequestID: "r", SessionKey: "chat:s", StartedAt: at, Transcript: requestTranscript("目标")}
	e := &Extractor{store: store, source: extractionFixture{batch: ExtractBatch{Requests: []ExtractedRequest{request}, Next: ExtractCursor{at, "r"}}, reply: "最后的助手回复"}, enabled: func() bool { return true }}
	e.run(context.Background(), now)
	require.Empty(t, e.Status().LastError)
	require.Equal(t, now.UnixMilli(), e.Status().LastSuccessAt)
	require.False(t, e.Status().Running)
	turns := storedTestTurns(t, store)
	require.Len(t, turns, 1)
	require.Equal(t, "最后的助手回复", turns[0].AssistantText)
	var endedAt int64
	require.NoError(t, store.db.QueryRow(`SELECT ended_at FROM sessions`).Scan(&endedAt))
	require.Equal(t, now.UnixMilli(), endedAt)
	status, err := store.Status(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 1, status.Sessions)
	require.Equal(t, 1, status.UserTurns)
	require.Equal(t, ExtractCursor{at, "r"}, status.Cursor)
	// 新请求到来重新打开会话，不把旧 ended_at 当成永久终态。
	request.RequestID, request.StartedAt = "r2", now.UnixMilli()
	require.NoError(t, store.ApplyExtractBatch(context.Background(), []ExtractedRequest{request}, ExtractCursor{request.StartedAt, "r2"}))
	require.NoError(t, store.db.QueryRow(`SELECT ended_at FROM sessions`).Scan(&endedAt))
	require.Zero(t, endedAt)
}

func TestExtractor_DisabledDoesNotReadAndFailurePreservesCursor(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	enabled := false
	e := &Extractor{store: store, source: extractionFixture{err: errors.New("日志读取失败")}, enabled: func() bool { return enabled }}
	e.run(context.Background(), time.Now())
	require.Zero(t, e.Status().LastRunAt)
	enabled = true
	e.run(context.Background(), time.Now())
	require.Contains(t, e.Status().LastError, "日志读取失败")
	cursor, err := store.ExtractCursor(context.Background())
	require.NoError(t, err)
	require.Equal(t, ExtractCursor{}, cursor)
	worker, err := StartExtractor(store, extractionFixture{}, func() bool { return false })
	require.NoError(t, err)
	require.NoError(t, worker.Close())
	require.NoError(t, worker.Close(), "重复停机可安全等待")
}

func TestResponseText_ExcludesReasoningAndTools(t *testing.T) {
	for _, raw := range []string{
		`{"content":[{"type":"thinking","text":"秘密"},{"type":"text","text":"回复"},{"type":"tool_use","input":{"text":"参数"}}]}`,
		`{"output":[{"type":"reasoning","summary":[{"text":"秘密"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"回复"}]}]}`,
		`{"choices":[{"message":{"content":"回复","reasoning_content":"秘密"}}]}`,
		`{"candidates":[{"content":{"parts":[{"thought":true,"text":"秘密"},{"text":"回复"},{"functionCall":{"name":"read"}}]}}]}`,
	} {
		text, err := ResponseText([]byte(raw))
		require.NoError(t, err)
		require.Equal(t, "回复", text)
	}
	_, err := ResponseText([]byte(`{"unexpected":true}`))
	require.Error(t, err)
}
