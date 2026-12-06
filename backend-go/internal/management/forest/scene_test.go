package forest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestScene_CompletePersistentAndRevisionAware(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), testUsage{})
	seedEcology(t, store, 300, now)
	scene, err := store.Scene(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(scene.Trees) != 300 || len(scene.Companions) < 20 || scene.Bounds.MinTreeSpacing != 40 {
		t.Fatalf("场景被分页截断: trees=%d companions=%d", len(scene.Trees), len(scene.Companions))
	}
	foundStorm, foundStones := false, false
	for _, c := range scene.Companions {
		if c.Round < 3 && c.Type == "aphids" {
			t.Fatal("瓢虫到达后仍输出蚜虫")
		}
		if c.ID == "storm:0" {
			foundStorm = true
			if c.TreeID != 40 {
				t.Fatal("风暴伴生物挂点被受影响树改写")
			}
		}
		if c.ID == "stones:0" {
			foundStones = true
		}
	}
	if !foundStorm || !foundStones {
		t.Fatal("风暴与踏石不能互相覆盖")
	}
	unchanged, err := store.Scene(ctx, &scene.Revision)
	if err != nil || unchanged != nil {
		t.Fatalf("未变场景应返回空: %v", err)
	}
	name := "林间第一棵"
	if err := store.EditTree(ctx, 1, TreeEdit{Name: &name}, now); err != nil {
		t.Fatal(err)
	}
	updated, err := store.Scene(ctx, &scene.Revision)
	if err != nil || updated == nil || updated.Revision <= scene.Revision || updated.Trees[0].Name != name {
		t.Fatalf("编辑后未更新场景: %v", err)
	}
	for _, test := range []struct{ x, y float64 }{{0, 0}, {10000, 0}, {scene.Trees[1].X, scene.Trees[1].Y}, {scene.Terrain.Pond.X, scene.Terrain.Pond.Y}} {
		if err := store.EditTree(ctx, 1, TreeEdit{X: &test.x, Y: &test.y}, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("非法位置未拒绝: %+v %v", test, err)
		}
	}
	if _, err := store.Tree(ctx, 99999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := store.Event(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE growth SET level=30;INSERT INTO rewards VALUES('fixture-budget',1000); INSERT INTO forest_resources VALUES('fixture-budget',1000,1000,1000)`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"trail", "watchtower", "stele"} {
		prior, err := store.Scene(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Redeem(ctx, id, now); err != nil {
			t.Fatal(err)
		}
		next, err := store.Scene(ctx, &prior.Revision)
		if err != nil || next == nil || next.Revision <= prior.Revision {
			t.Fatalf("兑换地标未更新场景: %s %v", id, err)
		}
	}
	final, err := store.Scene(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Terrain.Landmarks) != 2 || len(final.Terrain.Trail) == 0 {
		t.Fatal("景观拥有状态未接入场景")
	}
}

func TestEcology_RoundThresholdsAndCompanionLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), testUsage{})
	thresholds := map[int]string{5: "aphids", 8: "ladybug", 12: "bird", 16: "squirrel", 25: "mushrooms", 40: "storm", 44: "stones", 64: "fireflies", 80: "owl", 96: "round"}
	for n := 1; n <= 192; n++ {
		seedEcology(t, store, 1, now)
		if kind, ok := thresholds[(n-1)%96+1]; ok {
			var count int
			if err := store.db.QueryRow(`SELECT COUNT(*) FROM forest_events WHERE key=?`, kind+":"+string(rune('0'+(n-1)/96))).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("第 %d 棵未触发 %s", n, kind)
			}
		}
		if n == 4 {
			if _, err := store.Event(ctx, "aphids:0"); !errors.Is(err, ErrNotFound) {
				t.Fatal("虫害提前触发")
			}
		}
		if n == 5 {
			scene, err := store.Scene(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(scene.Companions) != 1 || scene.Companions[0].Type != "aphids" {
				t.Fatal("虫害伴生物缺失")
			}
		}
	}
}
