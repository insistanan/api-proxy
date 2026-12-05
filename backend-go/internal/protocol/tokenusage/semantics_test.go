package tokenusage

import "testing"

func TestTotalInputTokens(t *testing.T) {
	tests := []struct {
		name                            string
		input, cacheRead, cacheCreation int64
		want                            int64
	}{
		// 总量式：input 已含缓存读取（deepseek-flash / quick-opus55 实测）。
		{name: "总量式含读取", input: 121826, cacheRead: 120960, cacheCreation: 0, want: 121826},
		{name: "总量式含读取与创建", input: 115883, cacheRead: 93693, cacheCreation: 3443, want: 115883},
		// 未缓存式：input 只是余量（gemini / claude-sonnet 实测）。
		{name: "未缓存式", input: 2459, cacheRead: 73238, cacheCreation: 0, want: 75697},
		{name: "未缓存式仅创建", input: 0, cacheRead: 0, cacheCreation: 14246, want: 14246},
		// 创建量未计入 input 的中间形态。
		{name: "创建量超出 input", input: 1000, cacheRead: 500, cacheCreation: 1500, want: 2000},
		{name: "全零", input: 0, cacheRead: 0, cacheCreation: 0, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TotalInputTokens(tt.input, tt.cacheRead, tt.cacheCreation); got != tt.want {
				t.Fatalf("TotalInputTokens(%d, %d, %d) = %d, want %d",
					tt.input, tt.cacheRead, tt.cacheCreation, got, tt.want)
			}
		})
	}
}

func TestCacheHitRate(t *testing.T) {
	tests := []struct {
		name                            string
		input, cacheRead, cacheCreation int64
		want                            float64
	}{
		{name: "总量式不重复计缓存", input: 115883, cacheRead: 93693, cacheCreation: 3443, want: 80.85},
		{name: "总量式高命中", input: 121826, cacheRead: 120960, cacheCreation: 0, want: 99.29},
		{name: "未缓存式", input: 2459, cacheRead: 73238, cacheCreation: 0, want: 96.75},
		{name: "无缓存", input: 5000, cacheRead: 0, cacheCreation: 0, want: 0},
		{name: "无输入", input: 0, cacheRead: 0, cacheCreation: 0, want: 0},
		{name: "缓存读取超出 input 时按求和", input: 10, cacheRead: 500, cacheCreation: 0, want: 98.04},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CacheHitRate(tt.input, tt.cacheRead, tt.cacheCreation)
			if diff := got - tt.want; diff > 0.01 || diff < -0.01 {
				t.Fatalf("CacheHitRate(%d, %d, %d) = %.2f, want %.2f",
					tt.input, tt.cacheRead, tt.cacheCreation, got, tt.want)
			}
		})
	}
}

func TestCacheCoverageRate(t *testing.T) {
	// 保活覆盖率把读取与创建都算作被覆盖的缓存量。
	if got := CacheCoverageRate(115883, 93693, 3443); got < 83.8 || got > 83.9 {
		t.Fatalf("CacheCoverageRate = %.2f, want ≈83.9", got)
	}
	if got := CacheCoverageRate(0, 0, 0); got != 0 {
		t.Fatalf("CacheCoverageRate 全零 = %.2f, want 0", got)
	}
}
