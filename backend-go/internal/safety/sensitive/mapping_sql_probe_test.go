package sensitive

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// 仅在计时外用单连接重放，统计驱动 QueryContext 和 ExecContext 调用。
// 不统计事务控制、SQLite 内部触发器或磁盘 I/O。
type mappingSQLProbe struct {
	driver driver.Driver
	calls  int
}

func (p *mappingSQLProbe) Driver() driver.Driver { return p.driver }

func (p *mappingSQLProbe) Connect(context.Context) (driver.Conn, error) {
	conn, err := p.driver.Open(":memory:")
	if err != nil {
		return nil, err
	}
	return &mappingProbeConn{Conn: conn, probe: p}, nil
}

type mappingProbeConn struct {
	driver.Conn
	probe *mappingSQLProbe
}

func (c *mappingProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("计数连接不支持预编译语句，需同步统计语句执行次数")
}

func (c *mappingProbeConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *mappingProbeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.probe.calls++
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *mappingProbeConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.probe.calls++
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func newMappingSQLProbe(t testing.TB, source *MappingStore) (*MappingStore, *mappingSQLProbe) {
	t.Helper()
	probe := &mappingSQLProbe{driver: source.db.Driver()}
	db := sql.OpenDB(probe)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	store := &MappingStore{db: db, readDB: db, masterKeyPath: source.masterKeyPath, aead: source.aead, macKey: source.macKey}
	store.placeholderState.store = store
	require.NoError(t, store.initSchema())
	probe.calls = 0
	return store, probe
}

func TestScopedVault_QueryCountAfterGrant(t *testing.T) {
	source, _ := newMappingTestEnv(t)
	t.Cleanup(func() { require.NoError(t, source.Close()) })
	store, probe := newMappingSQLProbe(t, source)
	const scope = "history"
	grant := func(value string) {
		t.Helper()
		v := store.NewScopedVault(t.Context(), scope, nil)
		defer v.Clear()
		_, err := v.Mask(value, []RedactionMatch{{Type: "EMAIL", Original: value, End: len(value)}})
		require.NoError(t, err)
		require.NoError(t, v.CommitScope())
	}
	load := func(wantCalls, wantGrants int) uint64 {
		t.Helper()
		before := probe.calls
		v := store.NewScopedVault(t.Context(), scope, nil)
		defer v.Clear()
		require.NoError(t, v.Err())
		require.Equal(t, wantCalls, probe.calls-before)
		require.Equal(t, wantGrants, v.Generation())
		require.NotZero(t, v.KnownSnapshotID())
		return v.KnownSnapshotID()
	}
	// 稳定快照只查授权状态，版本变化后还需重新加载授权明细。
	grant("first@example.org")
	first := load(2, 1)
	require.Equal(t, first, load(1, 1))
	grant("second@example.org")
	second := load(2, 2)
	require.NotEqual(t, first, second)
	require.Equal(t, second, load(1, 2))
}
