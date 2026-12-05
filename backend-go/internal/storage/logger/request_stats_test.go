package logger

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 同一时间桶里混有“input 含缓存总量”和“input 只是未缓存余量”两种上游时，
// 命中率必须逐条归一后再汇总，不能拿汇总后的原始 inputTokens 当分母。
func TestQueryRequestStats_NormalizesMixedInputSemantics(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	now := time.Now()
	// quick-opus55 实测：input 已含缓存读取。
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "total-mode", APIType: "messages",
		Payload: []byte(`{"success":true,"status":"completed","inputTokens":115883,"cacheReadTokens":93693,"cacheCreationTokens":3443}`),
	}))
	// Anthropic 原生式：input 只是未缓存余量。
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "uncached-mode", APIType: "messages",
		Payload: []byte(`{"success":true,"status":"completed","inputTokens":2459,"cacheReadTokens":73238}`),
	}))
	// Chat 已拆分缓存，精确总量不能被启发式改小。
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "chat", APIType: "chat",
		Payload: []byte(`{"success":true,"status":"completed","inputTokens":100,"inputTotalTokens":150,"cacheReadTokens":50}`),
	}))
	require.NoError(t, store.Flush())

	filter := RequestStatsFilter{From: now.Add(-time.Hour).UnixMilli(), To: now.Add(time.Hour).UnixMilli()}
	result, err := store.QueryRequestStats(context.Background(), filter, time.Minute, nil)
	require.NoError(t, err)

	const wantInput = 115883 + 2459 + 73238 + 150
	want := float64(93693+73238+50) / wantInput * 100
	require.EqualValues(t, wantInput, result.Summary.TotalInputTokens)
	require.InDelta(t, want, result.Summary.CacheHitRate, 0.01)

	var point *RequestStatsPoint
	for i := range result.DataPoints {
		if result.DataPoints[i].RequestCount > 0 {
			point = &result.DataPoints[i]
			break
		}
	}
	require.NotNil(t, point)
	require.EqualValues(t, wantInput, point.InputTokens)
	require.InDelta(t, want, point.CacheHitRate, 0.01)
	// 原始 inputTokens 相加会得到 49% 左右，确认测试能区分错误口径。
	naive := float64(93693+73238) / float64(115883+2459+93693+73238) * 100
	require.Greater(t, point.CacheHitRate, naive+10)
}
