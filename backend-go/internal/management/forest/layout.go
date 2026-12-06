package forest

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
)

const clearingRadius = 120.0
const minTreeSpacing = 40.0
const RoundCapacity = 96

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Exclusion struct {
	Kind   string  `json:"kind"`
	A      Point   `json:"a"`
	B      Point   `json:"b"`
	Radius float64 `json:"radius"`
}

func forestRadius(n int64) float64 {
	return math.Max(240, math.Sqrt(clearingRadius*clearingRadius+900*float64(n)))
}

func seededRandom(seed string) *rand.Rand {
	hash := sha256.Sum256([]byte(seed))
	return rand.New(rand.NewPCG(binary.LittleEndian.Uint64(hash[:8]), binary.LittleEndian.Uint64(hash[8:16])))
}

func segmentDistance(p, a, b Point) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	if dx == 0 && dy == 0 {
		return math.Hypot(p.X-a.X, p.Y-a.Y)
	}
	t := math.Max(0, math.Min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(p.X-a.X-t*dx, p.Y-a.Y-t*dy)
}

func validGround(p Point, radius float64, exclusions []Exclusion) bool {
	if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) || math.Hypot(p.X, p.Y) > radius {
		return false
	}
	for _, zone := range exclusions {
		if segmentDistance(p, zone.A, zone.B) < zone.Radius {
			return false
		}
	}
	return true
}

func cell(v float64) int64 { return int64(math.Floor(v / minTreeSpacing)) }

// 候选评分和重试只依赖种子与序号；首轮在偏好方向附近采样，重试在当前森林环带内均匀采样，始终留在森林半径内。
func layoutCandidates(identity string, id int64, kind string) [][]Point {
	rng := seededRandom(fmt.Sprintf("%s:tree:%d", identity, id))
	radius := forestRadius(id)
	angle := float64(id) * 0.025
	switch kind {
	case "focus":
		angle += 2 * math.Pi / 3
	case "rest":
		angle += 4 * math.Pi / 3
	}
	preferred := clearingRadius + (radius-clearingRadius)*0.72
	center := Point{math.Cos(angle) * preferred, math.Sin(angle) * preferred}
	batches := make([][]Point, 32)
	for attempt := range batches {
		points := make([]Point, 24)
		for i := range points {
			if attempt == 0 {
				points[i] = Point{center.X + rng.NormFloat64()*(radius-clearingRadius)*0.35, center.Y + rng.NormFloat64()*(radius-clearingRadius)*0.35}
			} else {
				a := rng.Float64() * 2 * math.Pi
				r := math.Sqrt(clearingRadius*clearingRadius + rng.Float64()*(radius*radius-clearingRadius*clearingRadius))
				points[i] = Point{math.Cos(a) * r, math.Sin(a) * r}
			}
		}
		score := func(p Point) float64 {
			return math.Hypot(p.X-center.X, p.Y-center.Y)*0.4 + math.Abs(math.Hypot(p.X, p.Y)-preferred)
		}
		sort.SliceStable(points, func(i, j int) bool { return score(points[i]) < score(points[j]) })
		batches[attempt] = points
	}
	return batches
}

// nearby 注入格子近邻查询；候选和几何约束为纯计算，数据库错误直接交回调用方。
func placeTree(identity string, id int64, kind string, exclusions []Exclusion, nearby func(Point) ([]Point, error)) (Point, error) {
	for _, points := range layoutCandidates(identity, id, kind) {
		for _, p := range points {
			if !validGround(p, forestRadius(id), exclusions) {
				continue
			}
			neighbors, err := nearby(p)
			if err != nil {
				return Point{}, err
			}
			valid := true
			for _, other := range neighbors {
				if math.Hypot(p.X-other.X, p.Y-other.Y) < minTreeSpacing {
					valid = false
					break
				}
			}
			if valid {
				return p, nil
			}
		}
	}
	return Point{}, fmt.Errorf("森林中未找到满足间距和地形约束的位置（树 %d）", id)
}
