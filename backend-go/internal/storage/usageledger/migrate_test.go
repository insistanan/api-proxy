package usageledger

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// 总量式上游（input 已含缓存）与未缓存式上游（input 只是余量）同处一天时，
// 日总量必须逐条归一后相加，否则缓存读取被重复计入。
func TestDaily_NormalizesMixedInputSemantics(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.Enable(ctx, time.UTC, day))
	// quick-opus55 实测：input 已是含缓存的总量。
	require.NoError(t, store.flush(ctx, time.UTC, []tokenusage.Fact{{
		AttemptID: "total-mode", At: day.Add(time.Hour), Source: tokenusage.SourceUpstream,
		Input: 115883, CacheRead: 93693, CacheCreation: 3443, Output: 500,
	}}, nil, day.Add(time.Hour), false, false))
	// Anthropic 原生式：input 只是未缓存余量。
	require.NoError(t, store.flush(ctx, time.UTC, []tokenusage.Fact{{
		AttemptID: "uncached-mode", At: day.Add(2 * time.Hour), Source: tokenusage.SourceUpstream,
		Input: 2459, CacheRead: 73238, Output: 200,
	}}, nil, day.Add(2*time.Hour), false, false))

	detail, err := store.Daily(ctx, day.Format(dayFormat), day.AddDate(0, 0, 1))
	require.NoError(t, err)
	// 归一后：115883 + (2459+73238) = 191580 输入，加输出 700。
	require.EqualValues(t, 115883+2459, detail.Upstream.Input)
	require.EqualValues(t, 191580, detail.Upstream.InputTotal)
	require.EqualValues(t, 192280, detail.Tokens)
	// 旧口径会把两条的 input+read+creation 全加一遍，多算 93693+3443。
	require.Less(t, detail.Tokens, int64(192280+93693+3443))

	days, err := store.Calendar(ctx, 2026, day.AddDate(0, 0, 1))
	require.NoError(t, err)
	for _, item := range days {
		if item.Date == day.Format(dayFormat) {
			require.EqualValues(t, detail.Tokens, item.Tokens)
		}
	}
}

// 旧库（无 input_total／revision 列）打开时应回填事实并重算分桶，且只做一次。
func TestOpen_BackfillsLegacyLedger(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "usage.db")
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE ledger_state (
		id INTEGER PRIMARY KEY CHECK (id = 1), enabled INTEGER NOT NULL DEFAULT 0,
		zone TEXT NOT NULL DEFAULT '', checkpoint INTEGER NOT NULL DEFAULT 0);
	INSERT INTO ledger_state(id, enabled, zone) VALUES(1, 1796457600000, 'Asia/Shanghai');
	CREATE TABLE usage_facts (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, attempt_id TEXT NOT NULL UNIQUE,
		at_ms INTEGER NOT NULL, protocol TEXT NOT NULL, model TEXT NOT NULL, source TEXT NOT NULL,
		input INTEGER NOT NULL, output INTEGER NOT NULL, creation INTEGER NOT NULL, cache_read INTEGER NOT NULL);
	CREATE TABLE usage_buckets (
		day TEXT NOT NULL, hour_ms INTEGER NOT NULL, model TEXT NOT NULL, source TEXT NOT NULL,
		input INTEGER NOT NULL, output INTEGER NOT NULL, creation INTEGER NOT NULL, cache_read INTEGER NOT NULL,
		attempts INTEGER NOT NULL, updated INTEGER NOT NULL, PRIMARY KEY(day, hour_ms, model, source));
	CREATE TABLE usage_gaps (start_day TEXT NOT NULL, end_day TEXT NOT NULL, PRIMARY KEY(start_day, end_day));`)
	require.NoError(t, err)
	// 2026-12-05 08:00 与 09:00（Asia/Shanghai）；同一小时里两种口径并存。
	hourOne := time.Date(2026, 12, 5, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	hourTwo := hourOne.Add(time.Hour)
	for _, fact := range []struct {
		id                    string
		at                    time.Time
		input, output, create int64
		read                  int64
	}{
		{"total", hourOne, 1000, 100, 0, 900},
		{"uncached", hourOne.Add(time.Minute), 50, 10, 0, 500},
		{"second", hourTwo, 200, 20, 30, 10},
	} {
		_, err := db.ExecContext(ctx, `INSERT INTO usage_facts(attempt_id, at_ms, protocol, model, source, input, output, creation, cache_read)
VALUES(?, ?, 'messages', 'mixed', 'upstream', ?, ?, ?, ?)`, fact.id, fact.at.UnixMilli(), fact.input, fact.output, fact.create, fact.read)
		require.NoError(t, err)
		local := fact.at.In(time.FixedZone("CST", 8*3600))
		_, err = db.ExecContext(ctx, `INSERT INTO usage_buckets VALUES(?, ?, 'mixed', 'upstream', ?, ?, ?, ?, 1, ?)
ON CONFLICT DO UPDATE SET input = input + excluded.input, output = output + excluded.output,
creation = creation + excluded.creation, cache_read = cache_read + excluded.cache_read, attempts = attempts + 1`,
			local.Format(dayFormat), local.Truncate(time.Hour).UnixMilli(), fact.input, fact.output, fact.create, fact.read, fact.at.UnixMilli())
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())

	// 事实已按保留期清理、分桶仍在的旧库：无法逐条重建，改用聚合值兜底。
	factsOnly := filepath.Join(t.TempDir(), "pruned.db")
	pruned, err := sqlitedb.Open(factsOnly)
	require.NoError(t, err)
	_, err = pruned.ExecContext(ctx, `CREATE TABLE ledger_state (
		id INTEGER PRIMARY KEY CHECK (id = 1), enabled INTEGER NOT NULL DEFAULT 0,
		zone TEXT NOT NULL DEFAULT '', checkpoint INTEGER NOT NULL DEFAULT 0);
	INSERT INTO ledger_state(id, enabled, zone) VALUES(1, 1796457600000, 'Asia/Shanghai');
	CREATE TABLE usage_facts (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, attempt_id TEXT NOT NULL UNIQUE,
		at_ms INTEGER NOT NULL, protocol TEXT NOT NULL, model TEXT NOT NULL, source TEXT NOT NULL,
		input INTEGER NOT NULL, output INTEGER NOT NULL, creation INTEGER NOT NULL, cache_read INTEGER NOT NULL);
	CREATE TABLE usage_buckets (
		day TEXT NOT NULL, hour_ms INTEGER NOT NULL, model TEXT NOT NULL, source TEXT NOT NULL,
		input INTEGER NOT NULL, output INTEGER NOT NULL, creation INTEGER NOT NULL, cache_read INTEGER NOT NULL,
		attempts INTEGER NOT NULL, updated INTEGER NOT NULL, PRIMARY KEY(day, hour_ms, model, source));
	CREATE TABLE usage_gaps (start_day TEXT NOT NULL, end_day TEXT NOT NULL, PRIMARY KEY(start_day, end_day));
	INSERT INTO usage_buckets VALUES('2026-11-01', 0, 'pruned', 'upstream', 1000, 50, 0, 500, 7, 1);`)
	require.NoError(t, err)
	require.NoError(t, pruned.Close())
	prunedStore, err := Open(factsOnly)
	require.NoError(t, err)
	defer prunedStore.Close()
	var fallback int64
	require.NoError(t, prunedStore.db.QueryRowContext(ctx, `SELECT input_total FROM usage_buckets
WHERE day = '2026-11-01' AND model = 'pruned'`).Scan(&fallback))
	// input 已含缓存（read <= input），取 max(1000, 500) = 1000。
	require.EqualValues(t, 1000, fallback)

	store, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	detail, err := store.Daily(ctx, "2026-12-05", time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	// 归一：1000（总量式）+ 550（未缓存式）+ 200（创建未计 input，取 input） = 1750 输入，加输出 130。
	require.EqualValues(t, 1250, detail.Upstream.Input)
	require.EqualValues(t, 1750, detail.Upstream.InputTotal)
	require.EqualValues(t, 1880, detail.Tokens)
	require.EqualValues(t, 3, detail.Upstream.Attempts)
	// 峰值小时按归一总量计，两条事实的 08:00 仍是峰值。
	require.NotNil(t, detail.PeakHour)
	require.Equal(t, 8, detail.PeakHour.Hour())
	require.Len(t, detail.Models, 1)
	require.EqualValues(t, 1880, detail.Models[0].Tokens)

	var revision int64
	require.NoError(t, store.db.QueryRowContext(ctx, `SELECT revision FROM ledger_state WHERE id = 1`).Scan(&revision))
	require.EqualValues(t, ledgerRevision, revision)
	// 迁移幂等：再次打开不重复累加。
	require.NoError(t, store.Close())
	reopened, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	detail, err = reopened.Daily(ctx, "2026-12-05", time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.EqualValues(t, 1880, detail.Tokens)
	require.EqualValues(t, 3, detail.Upstream.Attempts)
}

// 成长用量与活跃时间同样走归一口径。
func TestCredits_UseNormalizedInputTotal(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	start := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	require.NoError(t, store.Enable(ctx, time.UTC, start))
	require.NoError(t, store.flush(ctx, time.UTC, []tokenusage.Fact{
		{AttemptID: "total", At: start.Add(time.Hour), Source: tokenusage.SourceUpstream, Input: 1000, CacheRead: 900, Output: 100},
		{AttemptID: "uncached", At: start.Add(2 * time.Hour), Source: tokenusage.SourceUpstream, Input: 50, CacheRead: 500, Output: 10},
	}, nil, start, false, false))

	credits, err := store.Credits(ctx, 0)
	require.NoError(t, err)
	require.Len(t, credits, 2)
	require.EqualValues(t, 1100, credits[0].Tokens)
	require.EqualValues(t, 560, credits[1].Tokens)
	at, err := store.LatestGrowthUsage(ctx)
	require.NoError(t, err)
	require.EqualValues(t, start.Add(2*time.Hour).UnixMilli(), at)
}
