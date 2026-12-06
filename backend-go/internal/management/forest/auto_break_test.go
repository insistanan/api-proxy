package forest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

func TestAutoBreak_ActivityBoundaries(t *testing.T) {
	start := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC).UnixMilli()
	for _, test := range []struct {
		name                          string
		step                          int64
		keepalive, manual, historical bool
		pending                       bool
	}{
		{name: "恰好十分钟", step: activityGap, pending: true},
		{name: "超过十分钟", step: activityGap + 1},
		{name: "保活不计", step: activityGap, keepalive: true},
		{name: "手动状态打断", step: activityGap, manual: true},
		{name: "历史不计", step: activityGap, historical: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := autoBreakState{enabled: true}
			until := int64(0)
			if test.historical {
				until = start + 6*test.step
			}
			for i := int64(0); i <= 6; i++ {
				a.credit(tokenusage.Credit{Tokens: 1, At: start + i*test.step, Keepalive: test.keepalive}, test.manual, until)
			}
			if a.view(start+6*test.step).Pending != test.pending {
				t.Fatalf("提醒边界错误: %+v", a)
			}
			if test.pending && a.seq != 1 {
				t.Fatal("同窗口重复提醒")
			}
			if a.view(start + 6*test.step + activityGap + 1).Pending {
				t.Fatal("离开后仍显示过期提醒")
			}
		})
	}
	a := autoBreakState{enabled: true}
	a.credit(tokenusage.Credit{Tokens: 1, At: start + activityGap}, false, 0)
	a.credit(tokenusage.Credit{Tokens: 1, At: start}, false, 0)
	if a.windowStart != start+activityGap || a.lastActivity != start+activityGap {
		t.Fatal("迟到用量倒退了窗口")
	}
}

func TestAutoBreak_PersistedCommandsPauseAndRest(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	usage := &testUsage{}
	store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), usage)
	add := func(at time.Time) {
		t.Helper()
		usage.credits = append(usage.credits, tokenusage.Credit{Cursor: int64(len(usage.credits) + 1), Tokens: 1, At: at.UnixMilli()})
		if err := store.advance(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	for minute := 0; minute <= 50; minute += 10 {
		add(start.Add(time.Duration(minute) * time.Minute))
	}
	timer, err := store.Timer(ctx, start.Add(50*time.Minute))
	if err != nil || !timer.Auto.Pending || timer.Auto.Seq != 1 {
		t.Fatalf("满五十分钟未提醒: %+v %v", timer, err)
	}
	previous := timer.Revision
	timer, err = store.ChangeAutoBreak(ctx, AutoBreakCommand{Revision: timer.Revision, Action: "snooze"}, start.Add(50*time.Minute))
	if err != nil || timer.Auto.Pending || timer.Revision != previous+1 {
		t.Fatalf("推迟失败: %+v %v", timer, err)
	}
	if _, err := store.ChangeAutoBreak(ctx, AutoBreakCommand{Revision: previous, Action: "disable"}, start.Add(50*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatal("过期命令未拒绝")
	}
	add(start.Add(59 * time.Minute))
	timer, err = store.Timer(ctx, start.Add(59*time.Minute))
	if err != nil || timer.Auto.Pending {
		t.Fatal("推迟期内重复提醒")
	}
	add(start.Add(60 * time.Minute))
	timer, err = store.Timer(ctx, start.Add(60*time.Minute))
	if err != nil || !timer.Auto.Pending || timer.Auto.Seq != 2 {
		t.Fatal("推迟后未再次提醒")
	}
	timer, err = store.ChangeAutoBreak(ctx, AutoBreakCommand{Revision: timer.Revision, Action: "disable"}, start.Add(60*time.Minute))
	if err != nil || timer.Auto.Enabled || timer.Auto.Pending {
		t.Fatal("关闭未清理提醒")
	}
	timer, err = store.ChangeAutoBreak(ctx, AutoBreakCommand{Revision: timer.Revision, Action: "enable"}, start.Add(90*time.Minute))
	if err != nil || timer.Auto.Pending || timer.Auto.WindowStart != 0 {
		t.Fatal("重开补弹过期提醒")
	}
	for minute := 90; minute <= 140; minute += 10 {
		add(start.Add(time.Duration(minute) * time.Minute))
	}
	timer, err = store.Timer(ctx, start.Add(140*time.Minute))
	if err != nil || !timer.Auto.Pending {
		t.Fatal("新窗口未提醒")
	}
	timer, err = store.ChangeTimer(ctx, TimerCommand{Revision: timer.Revision, Action: "rest", Minutes: 10}, start.Add(140*time.Minute))
	if err != nil || timer.Auto.Pending || timer.Auto.WindowStart != 0 {
		t.Fatal("开始休息未清理窗口")
	}
	for _, mode := range []string{"focus", "focus-due", "paused", "rest", ""} {
		if _, err := store.db.Exec(`UPDATE timer SET mode=?,wait_started=?`, mode, start.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		add(start.Add(150 * time.Minute))
		a, err := readAutoBreak(ctx, store.db)
		if err != nil || a.windowStart != 0 || a.pendingSince != 0 {
			t.Fatalf("手动模式 %s 未暂停检测: %+v %v", mode, a, err)
		}
	}
}
