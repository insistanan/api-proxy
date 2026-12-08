package forest

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
)

const RoundCapacity = 96
const cellSize = 80.0 // 覆盖所有密度档位的最大间距，跨档不用改变空间索引。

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

type density struct {
	Tier            int
	Spacing, Height float64
}

func forestDensity(n int64) density {
	switch {
	case n < 25:
		return density{0, 78, 116}
	case n < 96:
		return density{1, 58, 102}
	case n < 300:
		return density{2, 44, 88}
	default:
		return density{3, 34, 74}
	}
}

func layoutRadius(n int64) float64 {
	return math.Max(130, forestDensity(n).Spacing*math.Sqrt(float64(max(1, n)))*1.2)
}

// 可编辑范围只扩展，换档收紧自动布局时仍容纳之前手动摆放的树。
func forestRadius(n int64) float64 {
	radius := math.Max(240, layoutRadius(n))
	for _, end := range []int64{24, 95, 299} {
		if n > end {
			radius = math.Max(radius, layoutRadius(end))
		}
	}
	return math.Max(radius, math.Sqrt(14400+900*float64(n)))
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

func cell(v float64) int64 { return int64(math.Floor(v / cellSize)) }

// 树丛与散点共用不规则林缘；档位参与种子，同档新增树不移动已有树。
func placeTree(identity string, id, count int64, exclusions []Exclusion, nearby func(Point) ([]Point, error)) (Point, error) {
	d := forestDensity(count)
	radius := layoutRadius(count)
	shape := seededRandom(fmt.Sprintf("%s:groves:%d", identity, d.Tier))
	phase := shape.Float64() * 2 * math.Pi
	centers := make([]Point, 3+d.Tier)
	for i := range centers {
		centers[i] = Point{(shape.Float64() - .5) * radius, (shape.Float64() - .5) * radius * .8}
	}
	rng := seededRandom(fmt.Sprintf("%s:tier:%d:tree:%d", identity, d.Tier, id))
	for attempt := 0; attempt < 4096; attempt++ {
		x, y := (rng.Float64()*2-1)*radius, (rng.Float64()*2-1)*radius
		if attempt < 256 && rng.Float64() < .7 {
			center := centers[rng.IntN(len(centers))]
			x, y = center.X+rng.NormFloat64()*radius*.27, center.Y+rng.NormFloat64()*radius*.27
		}
		a := math.Atan2(y, x)
		edge := radius * (.80 + .12*math.Sin(3*a+phase) + .07*math.Sin(5*a-phase))
		if math.Hypot(x, y) > edge {
			continue
		}
		p := Point{x, y*.70 + math.Sin(x/radius*3+phase)*radius*.08}
		if !validGround(p, forestRadius(count), exclusions) {
			continue
		}
		neighbors, err := nearby(p)
		if err != nil {
			return Point{}, err
		}
		valid := true
		for _, other := range neighbors {
			if math.Hypot(p.X-other.X, p.Y-other.Y) < d.Spacing {
				valid = false
				break
			}
		}
		if valid {
			return p, nil
		}
	}
	return Point{}, fmt.Errorf("森林中未找到满足间距和地形约束的位置（树 %d）", id)
}
