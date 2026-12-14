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
}

// 搜索请求没有模型字段，统计里不应把它算成“未知模型”，须按搜索渠道名归属。
func TestQueryRequestStats_SearchModelFallsBackToChannel(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	now := time.Now()
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "search-tvly", APIType: "search",
		Payload: []byte(`{"success":true,"status":"completed","channelName":"tvly"}`),
	}))
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "search-blank-model", APIType: "search",
		Payload: []byte(`{"success":true,"status":"completed","channelName":"tvly","model":""}`),
	}))
	require.NoError(t, store.Flush())

	filter := RequestStatsFilter{From: now.Add(-time.Hour).UnixMilli(), To: now.Add(time.Hour).UnixMilli()}
	result, err := store.QueryRequestStats(context.Background(), filter, time.Minute, nil)
	require.NoError(t, err)
	require.Len(t, result.Models, 1)
	require.Equal(t, "tvly", result.Models[0].Name)
	require.EqualValues(t, 2, result.Models[0].RequestCount)
	// 搜索渠道名会进入候选项，但渠道维度不再重复计数为“未知模型”。
	require.Equal(t, []string{"tvly"}, result.Facets.Models)

	// 请求日志页的模型维度使用同一口径。
	page, err := store.QueryRequestLogPage(context.Background(), RequestLogPageOptions{
		From: filter.From, To: filter.To, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, page.Payloads, 2)
}

// 同一时间桶里混有“input 含缓存总量”和“input 只是未缓存余量”两种上游时，
// 分桶统计同样必须逐条归一后再汇总。
func TestQueryRequestStats_NormalizesPointInput(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	now := time.Now()
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "total-mode", APIType: "messages",
		Payload: []byte(`{"success":true,"status":"completed","inputTokens":115883,"cacheReadTokens":93693,"cacheCreationTokens":3443}`),
	}))
	require.NoError(t, store.RecordRequest(RequestLogRecord{
		UnixMilli: now.UnixMilli(), RequestID: "uncached-mode", APIType: "messages",
		Payload: []byte(`{"success":true,"status":"completed","inputTokens":2459,"cacheReadTokens":73238}`),
	}))
	require.NoError(t, store.Flush())

	filter := RequestStatsFilter{From: now.Add(-time.Hour).UnixMilli(), To: now.Add(time.Hour).UnixMilli()}
	result, err := store.QueryRequestStats(context.Background(), filter, time.Minute, nil)
	require.NoError(t, err)

	var point *RequestStatsPoint
	for i := range result.DataPoints {
		if result.DataPoints[i].RequestCount > 0 {
			point = &result.DataPoints[i]
			break
		}
	}
	require.NotNil(t, point)
	require.EqualValues(t, 115883+2459+73238, point.InputTokens)
	require.InDelta(t, float64(93693+73238)/(115883+2459+73238)*100, point.CacheHitRate, 0.01)
	// 原始 inputTokens 相加会得到 49% 左右，确认测试能区分错误口径。
	naive := float64(93693+73238) / float64(115883+2459+93693+73238) * 100
	require.Greater(t, point.CacheHitRate, naive+10)
}
