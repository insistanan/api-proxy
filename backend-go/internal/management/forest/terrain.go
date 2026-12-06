package forest

import "math"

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

// 所有水域从建库起固定；显示阈值正好为排斥区最近距离，未显示时不会挡住可用林地。
func makeTerrain(seed string, radius float64, trail, watchtower, stele bool) (Terrain, []Exclusion) {
	rng := seededRandom(seed + ":terrain")
	angle := rng.Float64() * 2 * math.Pi
	rotate := func(x, y float64) Point {
		return Point{x*math.Cos(angle) - y*math.Sin(angle), x*math.Sin(angle) + y*math.Cos(angle)}
	}
	t := Terrain{ClearingRadius: clearingRadius, Trail: []Point{}, StreamWidth: 18, Pond: rotate(570, 80), PondRX: 65, PondRY: 42, Landmarks: []Landmark{}}
	stream := []Point{rotate(390, -70), rotate(440, -15), rotate(505, 0), t.Pond}
	exclusions := []Exclusion{{Kind: "circle", Radius: clearingRadius}}
	streamNear := math.Inf(1)
	for i := 1; i < len(stream); i++ {
		zone := Exclusion{Kind: "capsule", A: stream[i-1], B: stream[i], Radius: 24}
		exclusions = append(exclusions, zone)
		streamNear = math.Min(streamNear, segmentDistance(Point{}, zone.A, zone.B)-zone.Radius)
	}
	// 圆形保留区完整覆盖椭圆及其岸边，客户端使用同一份几何数据。
	pondZone := Exclusion{Kind: "circle", A: t.Pond, B: t.Pond, Radius: t.PondRX + 12}
	exclusions = append(exclusions, pondZone)
	t.StreamVisible = radius >= streamNear
	t.PondVisible = radius >= math.Hypot(t.Pond.X, t.Pond.Y)-pondZone.Radius
	t.Stream = []Point{}
	if t.StreamVisible {
		t.Stream = stream
	}
	if trail {
		t.Trail = []Point{rotate(-45, 0), rotate(-120, 15), rotate(-radius*0.65, 30), rotate(-radius, 10)}
	}
	if watchtower {
		t.Landmarks = append(t.Landmarks, Landmark{ID: "watchtower", Point: rotate(25, -40)})
	}
	if stele {
		t.Landmarks = append(t.Landmarks, Landmark{ID: "stele", Point: rotate(45, 45)})
	}
	return t, exclusions
}
