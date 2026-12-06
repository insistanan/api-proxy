package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/storage/logger"
)

func TestInsightsLogSource_StopsAtPendingSkipsCompactionAndExtractsOriginalInput(t *testing.T) {
	logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logs.Close()) })
	now := time.Now()
	start := now.Add(-10 * time.Minute).UnixMilli()
	write := func(id string, at int64, ended bool, compaction string) {
		t.Helper()
		lifecycle := logger.RequestLifecycle{StartedAt: at, ConversationID: "session", ClientFamily: "test", CompactionKind: compaction, AgentID: "", Status: "processing"}
		body, err := json.Marshal(lifecycle)
		require.NoError(t, err)
		require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: id, APIType: "chat", Phase: logger.PhaseRequestStart, UnixMilli: at, Body: string(body)}))
		require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: id, APIType: "chat", Phase: logger.PhaseClientRequest, UnixMilli: at + 1, Body: `{"messages":[{"role":"system","content":"注入"},{"role":"user","content":"主人原文"}]}`}))
		if ended {
			lifecycle.EndedAt, lifecycle.Status = at+100, "success"
			body, err = json.Marshal(lifecycle)
			require.NoError(t, err)
			require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: id, APIType: "chat", Phase: logger.PhaseRequestEnd, UnixMilli: at + 100, Body: string(body)}))
		}
	}
	write("r1", start, true, "")
	write("r2", start+1000, true, "compact")
	write("r3", start+2000, false, "")
	write("r4", start+3000, true, "")
	require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: "r1", APIType: "chat", Phase: logger.PhaseStreamSynth, UnixMilli: start + 101, Body: `{"choices":[{"message":{"content":"完整回复"}}]}`}))
	require.NoError(t, logs.Flush())
	source := insightsLogSource{logs: logs}
	batch, err := source.ReadBatch(context.Background(), insights.ExtractCursor{}, now)
	require.NoError(t, err)
	require.Len(t, batch.Requests, 1)
	require.Equal(t, "主人原文", batch.Requests[0].Transcript.Turns[0].UserText)
	require.Equal(t, "r2", batch.Next.RequestID, "不能越过未结束请求")
	batch, err = source.ReadBatch(context.Background(), batch.Next, now.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, batch.Requests, 2, "超过 30 分钟的请求允许推进")
	require.Equal(t, "r4", batch.Next.RequestID)
	reply, err := source.ReadReply(context.Background(), "r1")
	require.NoError(t, err)
	require.Equal(t, "完整回复", reply)
}
