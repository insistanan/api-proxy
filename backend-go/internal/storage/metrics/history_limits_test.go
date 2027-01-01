package metrics

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCleanupStaleKeys_PreservesPendingRequests(t *testing.T) {
	m := newMetricsManager(20, 0.7)
	const base = "https://example.test"
	m.RecordRequestStart(base, "active", 1)
	started := time.Now().Add(-time.Minute)
	id := m.recordRequestConnectedAt(base, "pending", 1, "demo-model", started)
	m.cleanupStaleKeys()
	require.Len(t, m.keyMetrics, 2)
	require.Len(t, m.keyByTuple, 2)
	m.RecordRequestFinalizeFailure(base, "pending", 1, id)
	key := m.lookupKeyLocked(base, "pending", 1)
	require.Len(t, key.requestHistory, 1)
	require.Equal(t, started, key.requestHistory[0].Timestamp)
	require.Equal(t, "demo-model", key.requestHistory[0].Model)
	require.False(t, key.requestHistory[0].Success)
	m.RecordRequestEnd(base, "active", 1)
	m.cleanupStaleKeys()
	require.Len(t, m.keyByTuple, 1)
}

func TestLoadKeyHistory_RateLimitsDoNotOpenCircuit(t *testing.T) {
	s, err := NewSQLiteStore(&SQLiteStoreConfig{DBPath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	const base = "https://example.test"
	m := newMetricsManager(4, 0.7)
	for range 5 {
		id := m.RecordRequestConnected(base, "key", 0, "model")
		m.RecordRequestFinalizeRateLimit(base, "key", 0, id)
	}
	require.False(t, m.ShouldSuspendKey(base, "key", 0))
	key := m.lookupKeyLocked(base, "key", 0)
	require.EqualValues(t, 5, key.FailureCount)
	require.Empty(t, key.recentResults)

	record := PersistentRecord{APIType: "chat", MetricsKey: key.MetricsKey, Timestamp: time.Now(), SkipCircuit: true}
	require.NoError(t, s.batchInsertRecords([]PersistentRecord{record, record, record}))
	record.SkipCircuit = false
	require.NoError(t, s.batchInsertRecords([]PersistentRecord{record}))
	restored := newMetricsManager(4, 0.7)
	restored.store, restored.apiType = s, "chat"
	require.NoError(t, restored.loadFromStore())
	history := restored.keyMetrics[key.MetricsKey]
	require.NotNil(t, history)
	require.EqualValues(t, 4, history.FailureCount)
	require.Equal(t, []bool{false}, history.recentResults)
}

func TestLoadKeyHistory_AggregateBeforeTrimming(t *testing.T) {
	if testing.Short() {
		t.Skip("写入 12000 条历史记录")
	}
	s, err := NewSQLiteStore(&SQLiteStoreConfig{DBPath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	const count = 12000
	start := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	records := make([]PersistentRecord, count)
	for i := range records {
		records[i] = PersistentRecord{APIType: "chat", MetricsKey: "a", Timestamp: start.Add(time.Duration(i/3) * time.Second), Success: i != 0, Model: strconv.Itoa(i)}
	}
	records = append(records, PersistentRecord{APIType: "chat", MetricsKey: "b", Timestamp: start}, PersistentRecord{APIType: "messages", MetricsKey: "a", Timestamp: start})
	for start := 0; start < len(records); start += 1000 {
		require.NoError(t, s.batchInsertRecords(records[start:min(start+1000, len(records))]))
	}
	m := newMetricsManager(20, 0.7)
	m.store, m.apiType = s, "chat"
	require.NoError(t, m.loadFromStore())
	require.Len(t, m.keyMetrics, 2)
	key := m.keyMetrics["a"]
	require.EqualValues(t, count, key.RequestCount)
	require.EqualValues(t, count-1, key.SuccessCount)
	require.Equal(t, start, *key.LastFailureAt)
	require.Len(t, key.requestHistory, maxRequestHistoryPerKey)
	for i, record := range key.requestHistory {
		require.Equal(t, strconv.Itoa(i+count-maxRequestHistoryPerKey), record.Model)
	}
	require.Len(t, m.keyMetrics["b"].requestHistory, 1)
}

func TestHistorySince_OutOfOrderAndModelOrder(t *testing.T) {
	m := newMetricsManager(20, 0.7)
	now := time.Now()
	for i, age := range []time.Duration{2 * time.Hour, 2 * time.Minute, time.Hour, time.Minute} {
		m.recordRequestConnectedAt("url", "key", 1, strconv.Itoa(i), now.Add(-age))
	}
	stats := m.GetGlobalHistoricalStatsWithTokens(10*time.Minute, time.Minute)
	require.EqualValues(t, 2, stats.Summary.TotalRequests)
	points := m.GetKeyHistoricalStatsMultiURL([]string{"url"}, "key", 1, 10*time.Minute, time.Minute)
	var models []string
	for _, p := range points {
		if p.Model != "" {
			models = append(models, p.Model)
		}
	}
	require.Equal(t, []string{"1", "3"}, models)
}

func TestHistorySince_ResumesSearchAfterInversionExpires(t *testing.T) {
	m := newMetricsManager(20, 0.7)
	key := &KeyMetrics{}
	now := time.Now()
	for _, age := range []time.Duration{25 * time.Hour, 26 * time.Hour, time.Hour, time.Minute} {
		key.appendHistory(RequestRecord{Timestamp: now.Add(-age)})
	}
	require.NotZero(t, key.lastInversion)
	m.cleanupHistoryAtLocked(key, now)
	require.Zero(t, key.lastInversion)
	require.Len(t, key.historySince(now.Add(-5*time.Minute)), 1)
}

func TestHistorySince_NeutralRemovalRechecksNeighbors(t *testing.T) {
	m := newMetricsManager(20, 0.7)
	now := time.Now()
	var ids []uint64
	for _, age := range []time.Duration{time.Minute, time.Hour, 30 * time.Minute, 0} {
		ids = append(ids, m.recordRequestConnectedAt("url", "key", 1, "demo", now.Add(-age)))
	}
	key := m.lookupKeyLocked("url", "key", 1)
	m.RecordRequestFinalizeNeutral("url", "key", 1, ids[1])
	require.NotZero(t, key.lastInversion, "删除逆序右端后，后继仍可能早于左端")
	m.RecordRequestFinalizeNeutral("url", "key", 1, ids[2])
	require.Zero(t, key.lastInversion)
	require.Len(t, key.historySince(now.Add(-30*time.Second)), 1)
}

func BenchmarkGlobalHistoryShortWindow(b *testing.B) {
	m := newMetricsManager(20, 0.7)
	key := m.getOrCreateKeyLocked("url", "key", "mask")
	now := time.Now()
	for i := maxRequestHistoryPerKey; i > 0; i-- {
		key.appendHistory(RequestRecord{Timestamp: now.Add(-time.Duration(i) * 10 * time.Second), Success: true})
	}
	b.ReportAllocs()
	for b.Loop() {
		m.GetGlobalHistoricalStatsWithTokens(15*time.Minute, time.Minute)
	}
}
