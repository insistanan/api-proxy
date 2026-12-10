package forest

import (
	"context"
	"database/sql"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

const activityGap int64 = 10 * 60000
const activityGoal int64 = 50 * 60000

type AutoBreak struct {
	Enabled      bool  `json:"enabled"`
	Pending      bool  `json:"pending"`
	WindowStart  int64 `json:"windowStart"`
	ActiveMS     int64 `json:"activeMs"`
	SnoozedUntil int64 `json:"snoozedUntil"`
	Seq          int64 `json:"seq"`
}
type autoBreakState struct {
	enabled                                                   bool
	windowStart, lastActivity, snoozeUntil, pendingSince, seq int64
}

func readAutoBreak(ctx context.Context, db growthReader) (autoBreakState, error) {
	var a autoBreakState
	err := db.QueryRowContext(ctx, `SELECT enabled,window_start,last_activity,snooze_until,pending_since,seq FROM auto_break WHERE id=1`).Scan(&a.enabled, &a.windowStart, &a.lastActivity, &a.snoozeUntil, &a.pendingSince, &a.seq)
	return a, err
}
func (a autoBreakState) save(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE auto_break SET enabled=?,window_start=?,last_activity=?,snooze_until=?,pending_since=?,seq=? WHERE id=1`, a.enabled, a.windowStart, a.lastActivity, a.snoozeUntil, a.pendingSince, a.seq)
	return err
}
func (a autoBreakState) view(now int64) AutoBreak {
	return AutoBreak{Enabled: a.enabled, Pending: a.enabled && a.pendingSince > 0 && now >= a.lastActivity && now-a.lastActivity <= activityGap, WindowStart: a.windowStart, ActiveMS: max(0, a.lastActivity-a.windowStart), SnoozedUntil: a.snoozeUntil, Seq: a.seq}
}
func (a *autoBreakState) reset() {
	a.windowStart = 0
	a.lastActivity = 0
	a.pendingSince = 0
	a.snoozeUntil = 0
}
func (a *autoBreakState) credit(c tokenusage.Credit, manual bool, replayUntil int64) {
	if c.Tokens <= 0 || c.Keepalive || c.At <= replayUntil {
		return
	}
	at := max(c.At, a.lastActivity)
	if manual {
		a.reset()
		return
	}
	if a.windowStart == 0 || at-a.lastActivity > activityGap {
		a.windowStart = at
		a.pendingSince = 0
	}
	a.lastActivity = at
	if a.enabled && at-a.windowStart >= activityGoal && at >= a.snoozeUntil && a.pendingSince == 0 {
		a.pendingSince = at
		a.seq++
	}
}

type AutoBreakCommand struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
}

func (s *Store) ChangeAutoBreak(ctx context.Context, cmd AutoBreakCommand, now time.Time) (Timer, error) {
	return sqlitedb.TxResult(ctx, s.db, nil, "Forest", func(tx *sql.Tx) (Timer, error) {
		t, err := readTimer(ctx, tx, now)
		if err != nil {
			return t, err
		}
		if t.Revision != cmd.Revision {
			return t, ErrConflict
		}
		a, err := readAutoBreak(ctx, tx)
		if err != nil {
			return t, err
		}
		switch cmd.Action {
		case "snooze":
			a.snoozeUntil = now.UnixMilli() + activityGap
			a.pendingSince = 0
		case "enable":
			a.enabled = true
			a.pendingSince = 0
			if now.UnixMilli()-a.lastActivity > activityGap {
				a.reset()
			}
		case "disable":
			a.enabled = false
			a.pendingSince = 0
		default:
			return t, ErrInvalid
		}
		if err := a.save(ctx, tx); err != nil {
			return t, err
		}
		t.Revision++
		t.Auto = a.view(now.UnixMilli())
		if _, err := tx.ExecContext(ctx, `UPDATE timer SET revision=? WHERE id=1`, t.Revision); err != nil {
			return t, err
		}
		return t, nil
	})
}
