package forest

import (
	"context"
	"database/sql"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"time"
)

type Timer struct {
	Auto        AutoBreak `json:"auto"`
	Revision    int64     `json:"revision"`
	Mode        string    `json:"mode"`
	Started     int64     `json:"started"`
	Due         int64     `json:"due"`
	Duration    int64     `json:"duration"`
	Left        int64     `json:"left"`
	WaitStarted int64     `json:"waitStarted"`
	WaitDue     int64     `json:"waitDue"`
	ServerNow   int64     `json:"serverNow"`
}

type TimerCommand struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	Minutes  int64  `json:"minutes"`
}

type timerTransition struct {
	ctx    context.Context
	tx     *sql.Tx
	timer  *Timer
	growth *growth
	day    string
	now    time.Time
}

func (m *timerTransition) start(mode string, duration int64) {
	m.timer.Mode, m.timer.Started, m.timer.Due, m.timer.Duration, m.timer.Left = mode, m.timer.ServerNow, m.timer.ServerNow+duration, duration, 0
}

func (m *timerTransition) clear() {
	m.timer.Mode, m.timer.Started, m.timer.Due, m.timer.Duration, m.timer.Left = "", 0, 0, 0, 0
}

func (m *timerTransition) addSegment(kind string, from, to int64) error {
	if to <= from {
		return nil
	}
	_, err := m.tx.ExecContext(m.ctx, `INSERT INTO timer_segments(revision,kind,started,ended) VALUES(?,?,?,?)`, m.timer.Revision, kind, from, to)
	return err
}

func (m *timerTransition) finishFocus() error {
	if m.timer.Mode != "focus" {
		return nil
	}
	end := min(m.timer.Due, m.timer.ServerNow)
	if err := m.addSegment("focus", m.timer.Started, end); err != nil {
		return err
	}
	m.growth.focus += max(0, end-m.timer.Started)
	return nil
}

func (m *timerTransition) apply(action string, minutes int64) error {
	t := m.timer
	switch action {
	case "finish-focus":
		if t.Mode != "focus" || t.Due > t.ServerNow {
			return ErrInvalid
		}
		if err := m.finishFocus(); err != nil {
			return err
		}
		t.Mode = "focus-due"
	case "focus", "rest":
		if minutes == 0 || t.Mode == "rest" {
			return ErrInvalid
		}
		if err := m.finishFocus(); err != nil {
			return err
		}
		m.start(action, minutes*60000)
	case "pause":
		if t.Mode != "focus" || t.Due <= t.ServerNow {
			return ErrInvalid
		}
		if err := m.finishFocus(); err != nil {
			return err
		}
		t.Mode, t.Started, t.Left, t.Due = "paused", 0, t.Due-t.ServerNow, 0
	case "resume":
		if t.Mode != "paused" || t.Left == 0 {
			return ErrInvalid
		}
		m.start("focus", t.Left)
	case "handoff":
		if t.WaitStarted != 0 {
			return ErrInvalid
		}
		if err := m.finishFocus(); err != nil {
			return err
		}
		if t.Mode != "rest" {
			m.clear()
		}
		t.WaitStarted = t.ServerNow
		if minutes > 0 {
			t.WaitDue = t.ServerNow + minutes*60000
		}
	case "end-wait":
		if t.WaitStarted == 0 {
			return ErrInvalid
		}
		if err := m.addSegment("wait", t.WaitStarted, t.ServerNow); err != nil {
			return err
		}
		t.WaitStarted, t.WaitDue = 0, 0
	case "confirm-rest":
		if t.Mode != "rest" || t.Due > t.ServerNow {
			return ErrInvalid
		}
		if err := m.addSegment("rest", t.Started, t.Due); err != nil {
			return err
		}
		m.growth.rest += t.Duration
		if err := reward(m.ctx, m.tx, "daily-rest:"+m.day, 2); err != nil {
			return err
		}
		if err := event(m.ctx, m.tx, "daily-rest:"+m.day, m.day, m.now, 0, "林地安静了一会儿", "你抽空歇了歇，林间也跟着安静下来。今天的第一段休息，带来了 2 点成就。"); err != nil {
			return err
		}
		m.clear()
	case "end":
		if t.Mode == "" {
			return ErrInvalid
		}
		if err := m.finishFocus(); err != nil {
			return err
		}
		m.clear()
	default:
		return ErrInvalid
	}
	return nil
}

func (s *Store) Timer(ctx context.Context, now time.Time) (Timer, error) {
	return readTimer(ctx, s.db, now)
}

func readTimer(ctx context.Context, db growthReader, now time.Time) (Timer, error) {
	t := Timer{ServerNow: now.UnixMilli()}
	err := db.QueryRowContext(ctx, `SELECT revision,mode,started,due,duration,left_ms,wait_started,wait_due FROM timer WHERE id=1`).
		Scan(&t.Revision, &t.Mode, &t.Started, &t.Due, &t.Duration, &t.Left, &t.WaitStarted, &t.WaitDue)
	if err != nil {
		return t, err
	}
	a, err := readAutoBreak(ctx, db)
	t.Auto = a.view(t.ServerNow)
	return t, err
}

func (s *Store) ChangeTimer(ctx context.Context, cmd TimerCommand, now time.Time) (Timer, error) {
	day := s.usage.GrowthDate(now)
	if day == "" || cmd.Minutes < 0 || cmd.Minutes > 240 {
		return Timer{}, ErrInvalid
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "Forest", func(tx *sql.Tx) (Timer, error) {
		t, err := readTimer(ctx, tx, now)
		if err != nil {
			return t, err
		}
		if t.Revision != cmd.Revision {
			return t, ErrConflict
		}
		g, err := readGrowth(ctx, tx)
		if err != nil {
			return t, err
		}
		transition := timerTransition{ctx: ctx, tx: tx, timer: &t, growth: &g, day: day, now: now}
		if err := transition.apply(cmd.Action, cmd.Minutes); err != nil {
			return t, err
		}
		for g.focus >= focusGoal {
			g.focus -= focusGoal
			if err := plant(ctx, tx, "focus", day, now, g.level); err != nil {
				return t, err
			}
		}
		for g.rest >= restGoal {
			g.rest -= restGoal
			if err := plant(ctx, tx, "rest", day, now, g.level); err != nil {
				return t, err
			}
		}
		// 手动计时的状态切换本身即打断连续使用，避免一段无请求的手动专注跨接旧窗口。
		a, err := readAutoBreak(ctx, tx)
		if err != nil {
			return t, err
		}
		a.reset()
		if err := a.save(ctx, tx); err != nil {
			return t, err
		}
		t.Auto = a.view(t.ServerNow)
		t.Revision++
		if _, err := tx.ExecContext(ctx, `UPDATE timer SET revision=?,mode=?,started=?,due=?,duration=?,left_ms=?,wait_started=?,wait_due=? WHERE id=1`,
			t.Revision, t.Mode, t.Started, t.Due, t.Duration, t.Left, t.WaitStarted, t.WaitDue); err != nil {
			return t, fmt.Errorf("保存计时状态: %w", err)
		}
		if err := g.save(ctx, tx); err != nil {
			return t, err
		}
		if err := settleAchievements(ctx, tx); err != nil {
			return t, err
		}
		return t, nil
	})
}
