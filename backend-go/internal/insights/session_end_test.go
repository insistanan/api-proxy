package insights

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type lastReplySource struct {
	extractionFixture
	requestID string
}

func (s *lastReplySource) ReadReply(_ context.Context, requestID string) (string, error) {
	s.requestID = requestID
	if requestID == "final" {
		return "最终完成回复", nil
	}
	return "", nil // 首次请求只发起了工具调用。
}

func TestExtractor_CompletesIdleTurnFromLastRequest(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	at := now.Add(-4 * time.Hour).UnixMilli()
	requests := []ExtractedRequest{
		{RequestID: "first", SessionKey: "chat:s", StartedAt: at, Transcript: requestTranscript("修复问题")},
		{RequestID: "final", SessionKey: "chat:s", StartedAt: at + 1, Transcript: requestTranscript("修复问题")},
	}
	require.NoError(t, store.ApplyExtractBatch(ctx, requests, ExtractCursor{at + 1, "final"}))
	source := &lastReplySource{}
	e := &Extractor{store: store, source: source}
	require.NoError(t, e.finishIdleSessions(ctx, now))
	require.Equal(t, "final", source.requestID, "一轮内可能有多个工具续轮请求，应读取会话最后一次请求的响应")
	turns := storedTestTurns(t, store)
	require.Len(t, turns, 1)
	require.Equal(t, "最终完成回复", turns[0].AssistantText)
}
