package forest

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLayout_TiersReflowAutomaticTreesAndKeepManualPositions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, threshold := range []int{25, 96, 300} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), testUsage{})
			seedEcology(t, store, threshold-1, now)
			before, err := store.Scene(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			manual := Point{before.Bounds.ForestRadius - 1, 0}
			if err := store.EditTree(ctx, 1, TreeEdit{X: &manual.X, Y: &manual.Y}, now); err != nil {
				t.Fatal(err)
			}
			seedEcology(t, store, 1, now)
			after, err := store.Scene(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if after.Bounds.LayoutTier != before.Bounds.LayoutTier+1 || after.Bounds.MinTreeSpacing >= before.Bounds.MinTreeSpacing || after.Bounds.TreeHeight >= before.Bounds.TreeHeight {
				t.Fatal("档位未改变密度和比例")
			}
			if after.Trees[0].X != manual.X || after.Trees[0].Y != manual.Y {
				t.Fatal("手动位置被重排")
			}
			moved := 0
			for i := 1; i < len(before.Trees); i++ {
				if math.Hypot(before.Trees[i].X-after.Trees[i].X, before.Trees[i].Y-after.Trees[i].Y) > 30 {
					moved++
				}
			}
			if moved < (threshold-2)*8/10 {
				t.Fatal("换档没有形成明显不同的布局")
			}
			assertScenePlacement(t, after)
			seedEcology(t, store, 1, now)
			stable, err := store.Scene(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i, tree := range after.Trees {
				if tree.X != stable.Trees[i].X || tree.Y != stable.Trees[i].Y {
					t.Fatal("同档增长移动了已有树")
				}
			}
			if !reflect.DeepEqual(after.Terrain, stable.Terrain) {
				t.Fatal("同档水域移动")
			}
		})
	}
}

func assertScenePlacement(t *testing.T, scene *Scene) {
	t.Helper()
	for i, tree := range scene.Trees {
		if !validGround(Point{tree.X, tree.Y}, scene.Bounds.ForestRadius, scene.Exclusions) {
			t.Fatalf("树 %d 压到地形", tree.ID)
		}
		for _, other := range scene.Trees[:i] {
			if math.Hypot(tree.X-other.X, tree.Y-other.Y) < scene.Bounds.MinTreeSpacing {
				t.Fatalf("树 %d 和 %d 间距不足", tree.ID, other.ID)
			}
		}
	}
}

func TestLayout_LegacyMigrationPreservesRecordsAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "forest.db")
	store := openTestForest(t, path, testUsage{})
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	seedEcology(t, store, 25, now)
	// 固定旧算法的一次候选，用来模拟升级前的自动坐标。
	identity := "legacy-fixture"
	rng := seededRandom(identity + ":tree:1")
	angle, preferred := .025, 206.4
	legacy := Point{math.Cos(angle)*preferred + rng.NormFloat64()*42, math.Sin(angle)*preferred + rng.NormFloat64()*42}
	if _, err := store.db.Exec(`UPDATE forest_identity SET value=?`, identity); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE trees SET x=?,y=?,name='留住树名' WHERE id=1`, legacy.X, legacy.Y); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE trees SET x=350.25,y=0,name='手动位置' WHERE id=2; INSERT INTO tree_accessories VALUES(1,'ribbon'); DELETE FROM forest_layout; DELETE FROM forest_terrain; DELETE FROM tree_positions`); err != nil {
		t.Fatal(err)
	}
	var events, resources, cursor int64
	if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM forest_events),(SELECT SUM(wood) FROM forest_resources),cursor FROM growth`).Scan(&events, &resources, &cursor); err != nil {
		t.Fatal(err)
	}
	if err := upgradeForest(ctx, store.db); err != nil {
		t.Fatal(err)
	}
	first, err := store.Scene(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Trees[0].Name != "留住树名" || first.Trees[0].Accessory != "ribbon" || first.Trees[0].X == legacy.X {
		t.Fatal("自动树未迁移或属性丢失")
	}
	if first.Trees[1].X != 350.25 || first.Trees[1].Y != 0 {
		t.Fatal("旧手动位置被覆盖")
	}
	var pins, afterEvents, afterResources, afterCursor int64
	if err := store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM tree_positions WHERE tree_id=2),(SELECT COUNT(*) FROM forest_events),(SELECT SUM(wood) FROM forest_resources),cursor FROM growth`).Scan(&pins, &afterEvents, &afterResources, &afterCursor); err != nil {
		t.Fatal(err)
	}
	if pins != 1 || events != afterEvents || resources != afterResources || cursor != afterCursor {
		t.Fatal("迁移改变了成长或生态数据")
	}
	if err := upgradeForest(ctx, store.db); err != nil {
		t.Fatal(err)
	}
	second, err := store.Scene(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("再次打开重复迁移")
	}
}

func TestLayout_MigrationFailureRollsBackCoordinates(t *testing.T) {
	store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), testUsage{})
	seedEcology(t, store, 3, time.Now())
	if _, err := store.db.Exec(`DELETE FROM forest_layout; CREATE TRIGGER reject_layout BEFORE INSERT ON forest_layout BEGIN SELECT RAISE(ABORT,'layout failed'); END`); err != nil {
		t.Fatal(err)
	}
	before, err := store.Scene(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgradeForest(context.Background(), store.db); err == nil {
		t.Fatal("迁移错误未传播")
	}
	after, err := store.Scene(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("失败后坐标或版本变化")
	}
	var pins int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM tree_positions`).Scan(&pins); err != nil {
		t.Fatal(err)
	}
	if pins != 0 {
		t.Fatal("失败后残留手动标记")
	}
}
