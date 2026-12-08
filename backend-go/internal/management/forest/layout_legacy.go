package forest

import (
	"fmt"
	"math"
)

// 旧版未保存手动标记。自动位置必定来自这组候选；不匹配的位置一律保留。
// 此处冻结旧算法的随机序列，只用于一次性识别，不能跟随新布局调整。
func legacyAutomatic(identity string, tree positionedTree) bool {
	rng := seededRandom(fmt.Sprintf("%s:tree:%d", identity, tree.ID))
	radius := math.Max(240, math.Sqrt(14400+900*float64(tree.ID)))
	angle := float64(tree.ID) * .025
	switch tree.Kind {
	case "focus":
		angle += 2 * math.Pi / 3
	case "rest":
		angle += 4 * math.Pi / 3
	}
	preferred := 120 + (radius-120)*.72
	center := Point{math.Cos(angle) * preferred, math.Sin(angle) * preferred}
	for attempt := 0; attempt < 32; attempt++ {
		for i := 0; i < 24; i++ {
			var p Point
			if attempt == 0 {
				p = Point{center.X + rng.NormFloat64()*(radius-120)*.35, center.Y + rng.NormFloat64()*(radius-120)*.35}
			} else {
				a := rng.Float64() * 2 * math.Pi
				r := math.Sqrt(14400 + rng.Float64()*(radius*radius-14400))
				p = Point{math.Cos(a) * r, math.Sin(a) * r}
			}
			if math.Hypot(p.X-tree.X, p.Y-tree.Y) < 1e-8 {
				return true
			}
		}
	}
	return false
}
