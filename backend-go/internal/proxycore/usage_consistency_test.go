package proxycore

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
	"insistanan/api-proxy/internal/storage/usageledger"
)

// 一次尝试的输入总量必须在请求日志、渠道日志与用量账本里是同一个值：
// 三处都从 tokenusage.AttemptNumbers 取数，任何一处各自重算都会分叉。
func TestAttemptInputTotalMatchesLedgerAndRequestLog(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage *types.Usage
		want  int64
	}{
		{"上游报告总量", &types.Usage{InputTokens: 400, InputTotalTokens: 1000, CacheReadInputTokens: 600, OutputTokens: 50}, 1000},
		{"上游缺总量按各项估算", &types.Usage{InputTokens: 400, CacheReadInputTokens: 600, OutputTokens: 50}, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logStore := setupLifecycleLogStore(t)
			requestLogs := metrics.NewRequestLogStore(logStore)
			channelLogs := metrics.NewChannelLogStore()

			dbPath := filepath.Join(t.TempDir(), "usage.db")
			ledger, err := usageledger.Open(dbPath)
			require.NoError(t, err)
			start := time.Now().UTC().Add(-time.Minute)
			require.NoError(t, ledger.Enable(context.Background(), time.UTC, start))

			c := newAttemptTestContext(context.Background())
			c.Request = c.Request.WithContext(tokenusage.WithRecorder(c.Request.Context(), ledger.Record))
			c.State.availability = &availabilityObservation{
				sent: true, upstreamStatusCode: 200, kind: "Messages", model: "model",
				upstream: &config.UpstreamConfig{},
			}

			a := UpstreamAttempt{Context: c, LogContext: AttemptLogContext{LogStore: channelLogs, RequestLogStore: requestLogs}, APIType: "Messages"}
			a.finish("https://example.invalid", "key", "req-usage", start, attemptResult{status: attemptCompleted, statusCode: 200, usage: tc.usage})

			require.NoError(t, logStore.Flush())
			entries, _, err := requestLogs.ListPage(context.Background(), logger.RequestLogPageOptions{PageSize: 10})
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, tc.want, entries[0].InputTotalTokens)

			recorded := channelLogs.Get(0)
			require.Len(t, recorded, 1)
			require.Equal(t, entries[0].InputTotalTokens, recorded[0].InputTotalTokens)
			require.Equal(t, entries[0].InputTokens, recorded[0].InputTokens)
			require.Equal(t, entries[0].CacheReadTokens, recorded[0].CacheReadTokens)
			require.Equal(t, entries[0].CacheCreationTokens, recorded[0].CacheCreationTokens)

			// Close 会排空账本队列，重新打开后再读，避免依赖后台刷新节奏。
			require.NoError(t, ledger.Close())
			reopened, err := usageledger.Open(dbPath)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reopened.Close()) })
			// 事实时间取记录时刻，与 Enable 的起点同用 UTC，避免跨时区的分桶日不一致。
			day := time.Now().UTC().Format("2006-01-02")
			detail, err := reopened.Daily(context.Background(), day, time.Now())
			require.NoError(t, err)
			require.Equal(t, int64(1), detail.Upstream.Attempts)
			require.Equal(t, int64(entries[0].InputTotalTokens), detail.Upstream.InputTotal)
		})
	}
}

func TestAttemptIdentity_ObservationSurvivesContextReplacement(t *testing.T) {
	c := newAttemptTestContext(context.Background())
	var facts []tokenusage.Fact
	c.Request = c.Request.WithContext(tokenusage.WithRecorder(c.Request.Context(), func(fact tokenusage.Fact) {
		facts = append(facts, fact)
	}))
	c.State.availability = &availabilityObservation{attemptID: "observed-attempt", startedAt: time.Now(), sent: true,
		upstreamStatusCode: 200, kind: "messages", model: "model", upstream: &config.UpstreamConfig{}}
	c.Request = c.Request.WithContext(logger.ContextWithAttemptID(c.Request.Context(), "later-context"))
	a := UpstreamAttempt{Context: c}
	result := attemptResult{status: attemptCompleted, statusCode: 200, usage: &types.Usage{InputTokens: 1, OutputTokens: 2}}
	a.finish("", "", "", time.Now(), result)
	a.finish("", "", "", time.Now(), result)
	require.Len(t, facts, 1)
	require.Equal(t, "observed-attempt", facts[0].AttemptID)
	require.Equal(t, "observed-attempt", logger.AttemptIDFromContext(c.Request.Context()))
	require.Equal(t, int64(1), facts[0].InputTotal)
}
