package forest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"math"
)

type Landmark struct {
	ID string `json:"id"`
	Point
}

type Terrain struct {
	ClearingRadius float64    `json:"clearingRadius"`
	Trail          []Point    `json:"trail"`
	Stream         []Point    `json:"stream"`
	StreamWidth    float64    `json:"streamWidth"`
	Pond           Point      `json:"pond"`
	PondRX         float64    `json:"pondRx"`
	PondRY         float64    `json:"pondRy"`
	StreamVisible  bool       `json:"streamVisible"`
	PondVisible    bool       `json:"pondVisible"`
	Landmarks      []Landmark `json:"landmarks"`
}

// 地形仅随档位变化，同档生长不让水岸从树下穿过；小地标预留区放在林侧。
func makeTerrain(seed string, count int64, trail, watchtower, stele bool) (Terrain, []Exclusion) {
	tier := forestDensity(count).Tier
	rng := seededRandom(fmt.Sprintf("%s:terrain:%d", seed, tier))
	angle := rng.Float64() * 2 * math.Pi
	scale := layoutRadius([]int64{12, 25, 96, 300}[tier])
	rotate := func(x, y float64) Point {
		return Point{x*math.Cos(angle) - y*math.Sin(angle), (x*math.Sin(angle) + y*math.Cos(angle)) * .7}
	}
	t := Terrain{Trail: []Point{}, Stream: []Point{}, StreamWidth: 14, Pond: rotate(scale*.43, scale*.18), PondRX: 48, PondRY: 30, Landmarks: []Landmark{}}
	tower, stone := rotate(-scale*.52, -60), rotate(-scale*.52, 65)
	zones := []Exclusion{{Kind: "circle", A: tower, B: tower, Radius: 38}, {Kind: "circle", A: stone, B: stone, Radius: 30}}
	path := []Point{tower, rotate(-scale*.27, 30), rotate(-scale*.08, 70), stone}
	for i := 1; i < len(path); i++ {
		zones = append(zones, Exclusion{Kind: "capsule", A: path[i-1], B: path[i], Radius: 12})
	}
	if tier > 0 {
		t.StreamVisible, t.PondVisible = true, true
		t.Stream = []Point{rotate(scale*.12, -scale*.35), rotate(scale*.25, -scale*.18), rotate(scale*.22, 0), t.Pond}
		for i := 1; i < len(t.Stream); i++ {
			zones = append(zones, Exclusion{Kind: "capsule", A: t.Stream[i-1], B: t.Stream[i], Radius: 23})
		}
		zones = append(zones, Exclusion{Kind: "circle", A: t.Pond, B: t.Pond, Radius: t.PondRX + 12})
	}
	if trail {
		t.Trail = path
	}
	if watchtower {
		t.Landmarks = append(t.Landmarks, Landmark{ID: "watchtower", Point: tower})
	}
	if stele {
		t.Landmarks = append(t.Landmarks, Landmark{ID: "stele", Point: stone})
	}
	return t, zones
}

func terrainFor(ctx context.Context, tx *sql.Tx, seed string, count int64, trail, tower, stele bool) (Terrain, []Exclusion, error) {
	tier := forestDensity(count).Tier
	var saved int
	err := tx.QueryRowContext(ctx, `SELECT variant FROM forest_terrain WHERE tier=?`, tier).Scan(&saved)
	if err == nil {
		t, zones := makeTerrain(fmt.Sprintf("%s:%d", seed, saved), count, trail, tower, stele)
		return t, zones, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Terrain{}, nil, err
	}
	pins, err := sqlitedb.QueryList(ctx, tx, func(row scanner, p *Point) error { return row.Scan(&p.X, &p.Y) }, `SELECT x,y FROM trees JOIN tree_positions ON tree_id=trees.id ORDER BY trees.id`)
	if err != nil {
		return Terrain{}, nil, err
	}
	// 跨档优先保留人工位置，用确定性地形变体避开它们。
	for variant := 0; variant < 512; variant++ {
		t, zones := makeTerrain(fmt.Sprintf("%s:%d", seed, variant), count, trail, tower, stele)
		clear := true
		for _, p := range pins {
			if !validGround(p, math.Inf(1), zones) {
				clear = false
				break
			}
		}
		if clear {
			if _, err := tx.ExecContext(ctx, `INSERT INTO forest_terrain(tier,variant) VALUES(?,?)`, tier, variant); err != nil {
				return Terrain{}, nil, err
			}
			return t, zones, nil
		}
	}
	return Terrain{}, nil, fmt.Errorf("无法在保留手动树位的同时安排森林地形")
}
