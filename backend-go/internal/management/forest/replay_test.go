package forest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

func drainGrowth(t *testing.T, s *Store, now time.Time) {
	t.Helper()
	for range 1000 {
		more, err := s.advanceBatch(context.Background(), now)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
	}
	t.Fatal("森林重放未结束")
}

func TestReplay_CrossDayQuietAchievementsAndVisitProtection(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	usage := &testUsage{credits: []tokenusage.Credit{{Cursor: 1, Tokens: 20000, At: start.UnixMilli()}, {Cursor: 2, Tokens: 2750000, At: start.AddDate(0, 0, 30).UnixMilli()}}}
	path := filepath.Join(t.TempDir(), "forest.db")
	db, err := openDatabase(ctx, path, usage)
	if err != nil {
		t.Fatal(err)
	}
	store := &Store{db: db, usage: usage}
	defer db.Close()
	if err := store.Visit(ctx, start.AddDate(0, 0, 90)); err != nil {
		t.Fatal(err)
	}
	drainGrowth(t, store, start.AddDate(0, 0, 90))
	if err := store.Visit(ctx, start.AddDate(0, 0, 90)); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		day    string
		count  int
		tokens int64
	}{{"2026-01-01", 1, 20000}, {"2026-01-31", 11, 2750000}} {
		var count int
		var tokens int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM trees WHERE day=?`, test.day).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT tokens FROM growth_days WHERE day=?`, test.day).Scan(&tokens); err != nil {
			t.Fatal(err)
		}
		if count != test.count || tokens != test.tokens {
			t.Fatalf("跨日结算错误: %s %d %d", test.day, count, tokens)
		}
	}
	first, err := store.Event(ctx, "achievement:first")
	if err != nil || first.At != start.UnixMilli() || first.TreeID != 1 {
		t.Fatalf("首次成就时间错误: %+v %v", first, err)
	}
	grove, err := store.Event(ctx, "achievement:grove")
	if err != nil || grove.At != usage.credits[1].At || grove.TreeID != 12 {
		t.Fatalf("里程碑时间错误: %+v %v", grove, err)
	}
	var disasters, loud int
	if err := db.QueryRow(`SELECT COUNT(*) FROM forest_events WHERE key LIKE 'absence:%'`).Scan(&disasters); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM forest_events WHERE quiet=0`).Scan(&loud); err != nil {
		t.Fatal(err)
	}
	feed, err := store.Events(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if disasters != 0 || loud != 0 || len(feed.Events) != 0 || feed.Cursor == 0 {
		t.Fatalf("历史推送或灾害: %d %d %+v", disasters, loud, feed)
	}
}

func TestReplay_HugeCreditRetainsHistoricalContextAcrossRestart(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	usage := &testUsage{credits: []tokenusage.Credit{{Cursor: 1, Tokens: 1000000000000, At: start.UnixMilli()}, {Cursor: 2, Tokens: 250000, At: start.AddDate(0, 0, 10).UnixMilli()}}}
	path := filepath.Join(t.TempDir(), "forest.db")
	store := openTestForest(t, path, usage)
	more, err := store.advanceBatch(ctx, start.AddDate(0, 0, 20))
	if err != nil || !more {
		t.Fatalf("大额事实必须继续追赶: %v %v", more, err)
	}
	before, err := readGrowth(ctx, store.db)
	if err != nil {
		t.Fatal(err)
	}
	if before.cursor != 1 || !before.pending() {
		t.Fatalf("提前消费下一事实: %+v", before)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTestForest(t, path, usage)
	more, err = reopened.advanceBatch(ctx, start.AddDate(0, 0, 20))
	if err != nil || !more {
		t.Fatalf("重启后无法继续结算: %v %v", more, err)
	}
	var wrong int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM trees WHERE day!='2026-01-01' OR planted!=?`, start.UnixMilli()).Scan(&wrong); err != nil {
		t.Fatal(err)
	}
	if wrong != 0 {
		t.Fatal("跨批积压丢失历史日期")
	}
	drainGrowth(t, reopened, start.AddDate(0, 0, 20))
	final, err := readGrowth(ctx, reopened.db)
	if err != nil {
		t.Fatal(err)
	}
	if final.cursor != 2 || final.tokens != 1000000250000 || final.pending() {
		t.Fatalf("大额结算不完整: %+v", final)
	}
}
