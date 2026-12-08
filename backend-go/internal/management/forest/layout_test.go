package forest

import (
	"errors"
	"math"
	"testing"
)

func TestLayout_DeterministicBoundedAndSpaced(t *testing.T) {
	for _, seed := range []string{"forest-a", "forest-b", "forest-c"} {
		for _, count := range []int64{1, 24, 25, 95, 96, 299, 300, 768, 3000} {
			if testing.Short() && count > 768 {
				continue
			}
			grid := map[[2]int64][]Point{}
			nearby := func(p Point) ([]Point, error) {
				var result []Point
				for x := cell(p.X) - 1; x <= cell(p.X)+1; x++ {
					for y := cell(p.Y) - 1; y <= cell(p.Y)+1; y++ {
						result = append(result, grid[[2]int64{x, y}]...)
					}
				}
				return result, nil
			}
			_, zones := makeTerrain(seed, count, false, false, false)
			central := 0
			for id := int64(1); id <= count; id++ {
				p, err := placeTree(seed, id, count, zones, nearby)
				if err != nil {
					t.Fatalf("%s count=%d: %v", seed, count, err)
				}
				again, err := placeTree(seed, id, count, zones, nearby)
				if err != nil || again != p {
					t.Fatalf("不可复现: %v %v %v", p, again, err)
				}
				if !validGround(p, forestRadius(count), zones) {
					t.Fatalf("越界: %v", p)
				}
				neighbors, _ := nearby(p)
				for _, other := range neighbors {
					if math.Hypot(p.X-other.X, p.Y-other.Y) < forestDensity(count).Spacing {
						t.Fatal("树木间距不足")
					}
				}
				if math.Hypot(p.X, p.Y) < layoutRadius(count)*.25 {
					central++
				}
				key := [2]int64{cell(p.X), cell(p.Y)}
				grid[key] = append(grid[key], p)
			}
			if count >= 24 && central == 0 {
				t.Fatalf("中心仍为空洞: %s %d", seed, count)
			}
		}
	}
}

func TestLayout_NoSpaceAndReadFailureAreErrors(t *testing.T) {
	zones := []Exclusion{{Kind: "circle", Radius: 1000}}
	if _, err := placeTree("x", 1, 1, zones, func(Point) ([]Point, error) { return nil, nil }); err == nil {
		t.Fatal("不可静默放置")
	}
	sentinel := errors.New("nearby failed")
	if _, err := placeTree("x", 1, 1, nil, func(Point) ([]Point, error) { return nil, sentinel }); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	for _, p := range []Point{{X: math.NaN()}, {Y: math.Inf(1)}, {X: 241}} {
		if validGround(p, 240, nil) {
			t.Fatalf("非法点通过: %v", p)
		}
	}
	if !validGround(Point{}, 240, nil) {
		t.Fatal("中心应允许种树")
	}
}

func TestTerrain_StableWithinTierAndWaterInsideForest(t *testing.T) {
	for _, seed := range []string{"a", "b", "c"} {
		for _, pair := range [][2]int64{{1, 24}, {25, 95}, {96, 299}, {300, 3000}} {
			a, zones := makeTerrain(seed, pair[0], true, true, true)
			b, _ := makeTerrain(seed, pair[1], true, true, true)
			if a.Pond != b.Pond || len(a.Landmarks) != 2 {
				t.Fatal("同档地形不应漂移")
			}
			if a.PondVisible {
				if math.Hypot(a.Pond.X, a.Pond.Y)+a.PondRX > layoutRadius(pair[0]) {
					t.Fatal("水域落在林外")
				}
				if validGround(a.Pond, forestRadius(pair[0]), zones) {
					t.Fatal("水域未保留")
				}
			}
		}
	}
}
