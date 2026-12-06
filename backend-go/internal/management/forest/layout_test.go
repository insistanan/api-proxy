package forest

import (
	"errors"
	"math"
	"testing"
)

func TestLayout_DeterministicBoundedAndSpaced(t *testing.T) {
	for _, seed := range []string{"forest-a", "forest-b", "forest-c"} {
		t.Run(seed, func(t *testing.T) {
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
			count := int64(3000)
			if testing.Short() {
				count = 768
			}
			for id := int64(1); id <= count; id++ {
				_, zones := makeTerrain(seed, forestRadius(id), false, false, false)
				kind := []string{"usage", "focus", "rest"}[id%3]
				p, err := placeTree(seed, id, kind, zones, nearby)
				if err != nil {
					t.Fatal(err)
				}
				again, err := placeTree(seed, id, kind, zones, nearby)
				if err != nil || again != p {
					t.Fatalf("不可复现: %v %v %v", p, again, err)
				}
				if !validGround(p, forestRadius(id), zones) || math.Hypot(p.X, p.Y) < clearingRadius {
					t.Fatalf("越界: %v", p)
				}
				neighbors, _ := nearby(p)
				for _, other := range neighbors {
					if math.Hypot(p.X-other.X, p.Y-other.Y) < minTreeSpacing {
						t.Fatal("树木间距不足")
					}
				}
				key := [2]int64{cell(p.X), cell(p.Y)}
				grid[key] = append(grid[key], p)
			}
		})
	}
}

func TestLayout_NoSpaceAndReadFailureAreErrors(t *testing.T) {
	_, zones := makeTerrain("x", 240, false, false, false)
	zones = append(zones, Exclusion{Kind: "circle", Radius: 1000})
	if _, err := placeTree("x", 1, "usage", zones, func(Point) ([]Point, error) { return nil, nil }); err == nil {
		t.Fatal("不可静默放置")
	}
	sentinel := errors.New("nearby failed")
	_, zones = makeTerrain("x", 240, false, false, false)
	if _, err := placeTree("x", 1, "usage", zones, func(Point) ([]Point, error) { return nil, sentinel }); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	for _, p := range []Point{{X: math.NaN()}, {Y: math.Inf(1)}, {X: 241}, {X: 0}} {
		if validGround(p, 240, zones) {
			t.Fatalf("非法点通过: %v", p)
		}
	}
}

func TestTerrain_HiddenWaterNeverBlocksReachableGround(t *testing.T) {
	for _, seed := range []string{"a", "b", "c"} {
		for _, radius := range []float64{240, 318, 390, 450, 500, 600, 1000} {
			terrain, zones := makeTerrain(seed, radius, true, true, true)
			again, _ := makeTerrain(seed, radius, true, true, true)
			if terrain.Pond != again.Pond || len(terrain.Landmarks) != 2 {
				t.Fatal("地形应固定且地标各一份")
			}
			for i, zone := range zones {
				if i == 0 {
					continue
				}
				nearest := segmentDistance(Point{}, zone.A, zone.B) - zone.Radius
				visible := terrain.StreamVisible
				if i == len(zones)-1 {
					visible = terrain.PondVisible
				}
				if !visible && nearest <= radius {
					t.Fatalf("隐形排斥区: %s %.1f %.1f", seed, radius, nearest)
				}
			}
		}
	}
}
