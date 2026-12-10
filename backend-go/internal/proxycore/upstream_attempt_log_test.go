package proxycore

import "github.com/stretchr/testify/require"

import "testing"

func TestCalculateRequestTPS(t *testing.T) {
	cases := []struct {
		name         string
		outputTokens int
		durationMs   int64
		firstTokenMs int64
		isStream     bool
		want         float64
	}{
		{
			name:         "正常流式输出扣除首字耗时",
			outputTokens: 200,
			durationMs:   5000,
			firstTokenMs: 1000,
			isStream:     true,
			want:         50,
		},
		{
			name:         "上游缓冲一次性吐出不计失真速度",
			outputTokens: 1024,
			durationMs:   29000,
			firstTokenMs: 28920,
			isStream:     true,
			want:         0,
		},
		{
			name:         "流式生成耗时等于零返回零",
			outputTokens: 300,
			durationMs:   1500,
			firstTokenMs: 1500,
			isStream:     true,
			want:         0,
		},
		{
			name:         "非流式正常输出计算总耗时速度",
			outputTokens: 120,
			durationMs:   2000,
			firstTokenMs: 0,
			isStream:     false,
			want:         60,
		},
		{
			name:         "非流式瞬回大段输出不计失真速度",
			outputTokens: 500,
			durationMs:   50,
			firstTokenMs: 0,
			isStream:     false,
			want:         0,
		},
		{
			name:         "超过合理上限的极端异常速度归零",
			outputTokens: 1000,
			durationMs:   1200,
			firstTokenMs: 900,
			isStream:     true,
			want:         0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := calculateRequestTPS(tc.outputTokens, tc.durationMs, tc.firstTokenMs, tc.isStream)
			require.Falsef(t, got != tc.want, "calculateRequestTPS(%d, %d, %d, %v) = %v, want %v",
				tc.outputTokens, tc.durationMs, tc.firstTokenMs, tc.isStream, got, tc.want)
		})
	}
}
