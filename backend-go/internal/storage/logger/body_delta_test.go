package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/storage/logbody"
)

// 同一请求的 client_request 与 upstream_request 只有少量差异时，上游正文按差分入库，
// 读取入口必须还原成与写入时完全一致的独立正文。
func TestUpstreamRequestBodyDeltaRoundTrip(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	shared := strings.Repeat("共享上下文-", 4000)
	clientBody, err := json.Marshal(map[string]any{"input": shared, "tag": "client"})
	require.NoError(t, err)
	upstreamBody, err := json.Marshal(map[string]any{"input": shared, "tag": "upstream"})
	require.NoError(t, err)
	require.True(t, len(upstreamBody) > 32<<10)

	now := time.Now()
	require.NoError(t, store.RecordTraffic(TrafficLog{
		RequestID: "req", UnixMilli: now.UnixMilli(), Phase: PhaseClientRequest, Body: string(clientBody),
	}))
	require.NoError(t, store.RecordTraffic(TrafficLog{
		RequestID: "req", UnixMilli: now.UnixMilli() + 1, Phase: PhaseUpstreamRequest, Body: string(upstreamBody),
	}))
	require.NoError(t, store.Flush())

	var (
		baseHash   string
		storedSize int
		prefix     int
		suffix     int
		encoding   string
	)
	require.NoError(t, store.readDB.QueryRow(`SELECT base_hash, LENGTH(body), prefix_runes, suffix_runes, encoding
		FROM traffic_bodies WHERE base_hash != ''`).Scan(&baseHash, &storedSize, &prefix, &suffix, &encoding))
	require.NotEmpty(t, baseHash)
	require.Positive(t, prefix)
	require.Positive(t, suffix)
	require.Less(t, storedSize, len(upstreamBody)/4, "差分正文应远小于完整上游正文")

	normalizedClient, _, _ := logbody.PrepareBody(clientBody)
	normalizedUpstream, _, _ := logbody.PrepareBody(upstreamBody)
	rows, err := store.QueryTrafficLogs(context.Background(), QueryOptions{To: math.MaxInt64})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byPhase := map[string]string{}
	for _, row := range rows {
		byPhase[row.Phase] = row.Body
	}
	require.Equal(t, normalizedClient, byPhase[PhaseClientRequest])
	require.Equal(t, normalizedUpstream, byPhase[PhaseUpstreamRequest])

	reader, err := OpenReadOnly(store.Path())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	detail, err := reader.QueryTrafficByRequestID(context.Background(), "req")
	require.NoError(t, err)
	require.Len(t, detail, 2)
	require.Equal(t, normalizedUpstream, detail[1].Body)
}

func TestBodyDeltaPreservesNonUTF8Bytes(t *testing.T) {
	// 已生成的差分可能引用非 UTF-8 正文；按字符计数定位后应复制原始字节。
	base, middle := "前\xff旧\xfe后", "新"
	columns := bodyColumns{
		bodyHash: sql.NullString{String: "delta", Valid: true}, baseHash: sql.NullString{String: "base", Valid: true},
		storedBody: []byte(middle), baseBody: []byte(base),
		encoding: sql.NullString{Valid: true}, baseEncoding: sql.NullString{Valid: true},
		prefixRunes: sql.NullInt64{Int64: 2, Valid: true}, suffixRunes: sql.NullInt64{Int64: 2, Valid: true},
	}
	body, err := columns.resolve("")
	require.NoError(t, err)
	require.Equal(t, "前\xff新\xfe后", body)
}

// 大正文按长度压缩入库，编码名留痕；读取路径自动解压。
func TestLargeBodyCompressedRoundTrip(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	body, err := json.Marshal(map[string]string{"text": strings.Repeat("可压缩正文内容。", 20000)})
	require.NoError(t, err)
	require.True(t, len(body) > 64<<10)
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "compressed", Phase: PhaseClientRequest, Body: string(body)}))
	require.NoError(t, store.Flush())

	var encoding string
	var storedSize int
	require.NoError(t, store.readDB.QueryRow(`SELECT encoding, LENGTH(body) FROM traffic_bodies`).Scan(&encoding, &storedSize))
	require.Equal(t, bodyEncodingGzip, encoding)
	require.Less(t, storedSize, len(body)/2)

	normalized, _, _ := logbody.PrepareBody(body)
	entries, err := store.QueryTrafficByRequestID(context.Background(), "compressed")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, normalized, entries[0].Body)
}

// 上游正文只是删掉客户端正文中的一段时，中间段为空仍建差分；差分键与完整正文键不相交。
func TestUpstreamBodyWithRemovedSegmentStoresEmptyDelta(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	head, tail := strings.Repeat("头", 4000), strings.Repeat("尾", 4000)
	client := head + `"removed":"field",` + tail
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseClientRequest, Body: client}))
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseUpstreamRequest, Body: head + tail}))
	require.NoError(t, store.Flush())

	var hash string
	var size int
	require.NoError(t, store.readDB.QueryRow(`SELECT body_hash, LENGTH(body) FROM traffic_bodies WHERE base_hash != ''`).Scan(&hash, &size))
	require.True(t, strings.HasPrefix(hash, deltaHashPrefix))
	require.Zero(t, size)
	entries, err := store.QueryTrafficByRequestID(context.Background(), "req")
	require.NoError(t, err)
	require.Len(t, entries, 2)
	require.Equal(t, head+tail, entries[1].Body)
}

// 基准正文损坏时上游正文按完整正文写入，日志写入不能因此被永久重试卡住。
func TestCorruptDeltaBaseDoesNotBlockWrites(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	shared := strings.Repeat("z", 20000)
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseClientRequest, Body: shared}))
	require.NoError(t, store.Flush())
	_, err = store.db.Exec(`UPDATE traffic_bodies SET encoding = 'unknown'`)
	require.NoError(t, err)
	// 重新打开以读取损坏的磁盘基底，避免热缓存是否已被后台清理影响测试路径。
	require.NoError(t, store.Close())
	store, err = Open(store.Path())
	require.NoError(t, err)

	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseUpstreamRequest, Body: shared + "tail"}))
	require.NoError(t, store.Flush())
	var deltas int
	require.NoError(t, store.readDB.QueryRow(`SELECT COUNT(*) FROM traffic_bodies WHERE base_hash != ''`).Scan(&deltas))
	require.Zero(t, deltas)
	var body []byte
	require.NoError(t, store.readDB.QueryRow(`SELECT b.body FROM traffic_logs t JOIN traffic_body_refs r ON r.traffic_id = t.id
		JOIN traffic_bodies b ON b.body_hash = r.body_hash WHERE t.phase = ?`, PhaseUpstreamRequest).Scan(&body))
	require.NotEmpty(t, body)
}

// 差分基准缺失时必须明确报错，不能返回半份正文。
func TestMissingDeltaBaseReportsError(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	shared := strings.Repeat("x", 20000)
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseClientRequest, Body: shared}))
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseUpstreamRequest, Body: shared + "tail"}))
	require.NoError(t, store.Flush())

	_, err = store.db.Exec(`DELETE FROM traffic_body_refs WHERE traffic_id IN
		(SELECT id FROM traffic_logs WHERE phase = 'client_request')`)
	require.NoError(t, err)
	_, err = store.db.Exec(`DELETE FROM traffic_bodies WHERE base_hash = ''`)
	require.NoError(t, err)
	_, err = store.QueryTrafficByRequestID(context.Background(), "req")
	require.ErrorContains(t, err, "基准")
}

// 旧库只有 body/hash 列时按原有语义读取，不要求迁移即可查询。
func TestReadOnlyLegacyBodiesWithoutDeltaColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	store, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, store.Close())

	raw, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	for _, statement := range []string{
		`DROP TRIGGER delete_traffic_body_ref`,
		`DROP TABLE traffic_body_refs`,
		`DROP TABLE traffic_bodies`,
		`CREATE TABLE traffic_bodies (body_hash TEXT PRIMARY KEY, body TEXT NOT NULL, created_at INTEGER NOT NULL)`,
		`CREATE TABLE traffic_body_refs (traffic_id INTEGER PRIMARY KEY, body_hash TEXT NOT NULL)`,
	} {
		_, err = raw.Exec(statement)
		require.NoError(t, err)
	}
	body := strings.Repeat("legacy-body-", 2000)
	now := time.Now().UnixMilli()
	result, err := raw.Exec(`INSERT INTO traffic_logs (unix_milli, timestamp, request_id, phase, body) VALUES (?, ?, ?, ?, '')`,
		now, time.Now().Format(time.RFC3339Nano), "legacy-ref", PhaseClientRequest)
	require.NoError(t, err)
	id, err := result.LastInsertId()
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO traffic_bodies (body_hash, body, created_at) VALUES ('legacy-hash', ?, ?)`, body, now)
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO traffic_body_refs (traffic_id, body_hash) VALUES (?, 'legacy-hash')`, id)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	reader, err := OpenReadOnly(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	entries, err := reader.QueryTrafficByRequestID(context.Background(), "legacy-ref")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, body, entries[0].Body)
}

// 差分基准仍被其它差分行引用时，清理与全量 Purge 都不能先删掉它。
func TestPurgeKeepsReferencedDeltaBase(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	shared := strings.Repeat("y", 20000)
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseClientRequest, Body: shared}))
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "req", Phase: PhaseUpstreamRequest, Body: shared + "tail"}))
	require.NoError(t, store.Flush())

	var hash string
	require.NoError(t, store.readDB.QueryRow(`SELECT body_hash FROM traffic_bodies WHERE base_hash = ''`).Scan(&hash))
	// 模拟基准正文已过保留期且客户端行的引用已不在：只剩差分行的 base_hash 能保护它。
	_, err = store.db.Exec(`DELETE FROM traffic_body_refs WHERE body_hash = ?`, hash)
	require.NoError(t, err)
	old := RetentionCutoff(time.Now()).Add(-time.Hour).UnixMilli()
	_, err = store.db.Exec(`UPDATE traffic_bodies SET created_at = ? WHERE body_hash = ?`, old, hash)
	require.NoError(t, err)
	_, _, err = store.cleanupExpired()
	require.NoError(t, err)

	var count int
	require.NoError(t, store.readDB.QueryRow(`SELECT COUNT(*) FROM traffic_bodies WHERE body_hash = ?`, hash).Scan(&count))
	require.Equal(t, 1, count, "仍被差分行引用的基准正文不能被清理")
	entries, err := store.QueryTrafficByRequestID(context.Background(), "req")
	require.NoError(t, err)
	require.Equal(t, shared+"tail", entries[1].Body)

	// 引用都已不在时，删除差分行要连带删掉失去最后一个依赖的基准。
	tx, err := store.db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`DELETE FROM traffic_body_refs`)
	require.NoError(t, err)
	var delta string
	require.NoError(t, tx.QueryRow(`SELECT body_hash FROM traffic_bodies WHERE base_hash = ?`, hash).Scan(&delta))
	require.NoError(t, deleteUnreferencedBody(context.Background(), tx, delta))
	require.NoError(t, tx.QueryRow(`SELECT COUNT(*) FROM traffic_bodies`).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, tx.Rollback())

	_, err = store.Purge(context.Background(), PurgeOptions{All: true})
	require.NoError(t, err)
	require.NoError(t, store.readDB.QueryRow(`SELECT COUNT(*) FROM traffic_bodies`).Scan(&count))
	require.Zero(t, count)
}
