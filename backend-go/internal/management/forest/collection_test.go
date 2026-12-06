package forest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestCollection_RedeemChecksLevelPointsResourcesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	store := openTestForest(t, filepath.Join(t.TempDir(), "forest.db"), testUsage{})
	if err := store.Redeem(ctx, "unknown-item", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未知商品未拒绝: %v", err)
	}
	if err := store.Redeem(ctx, "trail", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("等级不足未拒绝: %v", err)
	}
	if _, err := store.db.Exec(`UPDATE growth SET level=5`); err != nil {
		t.Fatal(err)
	}
	if err := store.Redeem(ctx, "trail", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("成就点不足未拒绝: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO rewards VALUES('fixture',100)`); err != nil {
		t.Fatal(err)
	}
	if err := store.Redeem(ctx, "trail", now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("材料不足未拒绝: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO forest_resources VALUES('fixture',20,0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := store.Redeem(ctx, "trail", now); err != nil {
		t.Fatal(err)
	}
	if err := store.Redeem(ctx, "trail", now); err != nil {
		t.Fatalf("重复兑换应幂等: %v", err)
	}
	world, err := store.World(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if world.Balance != 85 || world.Resources.Wood != 12 {
		t.Fatalf("兑换扣费或幂等不符: balance=%d resources=%+v", world.Balance, world.Resources)
	}
}
