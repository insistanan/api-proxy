package metrics

import (
	"math"
	"slices"
	"testing"
)

func TestPerformanceScores_PreserveThresholds(t *testing.T) {
	for _, thresholds := range [][3]float64{{500, 1000, 2000}, {2000, 5000, 10000}} {
		low, middle, high := thresholds[0], thresholds[1], thresholds[2]
		for _, test := range []struct{ value, want float64 }{
			{-1, 10}, {0, 10}, {math.NaN(), 10}, {low / 2, 15},
			{low, 15}, {(low + middle) / 2, 12.5}, {middle, 10},
			{(middle + high) / 2, 7.5}, {high, 5},
			{high + (high-middle)*2, 3}, {high + (high-middle)*6, 0},
		} {
			if got := latencyScore(test.value, low, middle, high); got != test.want {
				t.Errorf("latencyScore(%v, %v) = %v, want %v", test.value, thresholds, got, test.want)
			}
		}
	}
	for _, thresholds := range [][3]float64{{10, 30, 50}, {1, 5, 10}} {
		low, middle, high := thresholds[0], thresholds[1], thresholds[2]
		for _, test := range []struct{ value, want float64 }{
			{-1, 8}, {0, 8}, {math.NaN(), 8}, {low / 2, 2.5},
			{low, 5}, {(low + middle) / 2, 7.5}, {middle, 10},
			{(middle + high) / 2, 12.5}, {high, 15}, {high * 2, 15},
		} {
			if got := throughputScore(test.value, low, middle, high); got != test.want {
				t.Errorf("throughputScore(%v, %v) = %v, want %v", test.value, thresholds, got, test.want)
			}
		}
	}
}

func TestProfileSamples_PreserveWindowAndPercentiles(t *testing.T) {
	for _, count := range []int{0, 1, 2, 3, 10, 99, 100, 1000} {
		samples := make([]float64, count)
		for i := range samples {
			samples[i] = float64(count - i)
		}
		original := slices.Clone(samples)
		p50, p95, p99 := latencyPercentiles(samples)
		for i, percentile := range []float64{0.50, 0.95, 0.99} {
			want := 0.0
			if count > 0 {
				want = float64(int(float64(count)*percentile) + 1)
			}
			if got := [3]float64{p50, p95, p99}[i]; got != want {
				t.Errorf("count=%d percentile=%v: got %v, want %v", count, percentile, got, want)
			}
		}
		if !slices.Equal(samples, original) {
			t.Fatal("percentiles changed the chronological sample window")
		}
	}
	var samples []float64
	for i := range 10 {
		samples = appendProfileSample(samples, float64(i), 3)
	}
	if !slices.Equal(samples, []float64{7, 8, 9}) {
		t.Fatalf("window = %v, want [7 8 9]", samples)
	}
}

func TestProfileSnapshot_IsolatedValue(t *testing.T) {
	profile := &PerformanceProfile{PerformanceSnapshotView: PerformanceSnapshotView{
		BaseURL: "https://example.test", Model: "model", ActiveRequests: 2, HealthScore: 80,
	}}
	snapshot := profile.Snapshot()
	profile.ActiveRequests = 3
	snapshot.HealthScore = 0
	if snapshot.ActiveRequests != 2 || profile.HealthScore != 80 {
		t.Fatal("snapshot and profile share mutable state")
	}
}

func BenchmarkProfileSampleUpdate(b *testing.B) {
	profile := &PerformanceProfile{sampleWindowSize: 1000}
	for i := range 1000 {
		profile.ttfbSamples = append(profile.ttfbSamples, float64(i+1))
		profile.responseTimeSamples = append(profile.responseTimeSamples, float64(1000-i))
		profile.tokenSpeedSamples = append(profile.tokenSpeedSamples, float64(i+1))
	}
	snapshot := &PerformanceSnapshot{Success: true, TTFBMs: 200, TotalDurationMs: 1000, TokenSpeed: 30}
	manager := &ProfileManager{}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		manager.updateProfileWithSnapshot(profile, snapshot, RequestOutcomeSuccess)
	}
}
