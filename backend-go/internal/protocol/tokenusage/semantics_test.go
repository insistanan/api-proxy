package tokenusage

import (
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestOutputTokens(t *testing.T) {
	for _, test := range []struct {
		name  string
		usage *types.Usage
		want  int
	}{
		{name: "nil", want: 0},
		{name: "output_tokens", usage: &types.Usage{OutputTokens: 12, CompletionTokens: 9}, want: 12},
		{name: "completion_tokens fallback", usage: &types.Usage{CompletionTokens: 9}, want: 9},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, OutputTokens(test.usage))
		})
	}
}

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

func TestObservedInputTokens(t *testing.T) {
	tests := []struct {
		name                                           string
		reportedTotal, input, cacheRead, cacheCreation int64
		want                                           int64
	}{
		// 协议给出的总量优先：余量式数值 7000+3000 不会被启发式误判成 7000。
		{name: "已确认总量", reportedTotal: 10000, input: 7000, cacheRead: 3000, want: 10000},
		{name: "旧记录余量式", input: 2459, cacheRead: 73238, want: 75697},
		{name: "旧记录总量式", input: 121826, cacheRead: 120960, want: 121826},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ObservedInputTokens(tt.reportedTotal, tt.input, tt.cacheRead, tt.cacheCreation); got != tt.want {
				t.Fatalf("ObservedInputTokens = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestAttemptNumbers(t *testing.T) {
	unattributed := 100
	tests := []struct {
		name    string
		usage   *types.Usage
		want    AttemptTokens
		wantErr bool
	}{
		{name: "无用量", usage: nil, want: AttemptTokens{}},
		{
			name:  "Prompt 回退与 5m/1h 汇总",
			usage: &types.Usage{PromptTokens: 50, CacheCreation5mInputTokens: 20, CacheCreation1hInputTokens: 10},
			want:  AttemptTokens{Input: 50, CacheCreation: 30, InputTotal: 50},
		},
		{
			name:  "协议总量",
			usage: &types.Usage{InputTokens: 7000, CacheReadInputTokens: 3000, InputTotalTokens: 10000},
			want:  AttemptTokens{Input: 7000, CacheRead: 3000, InputTotal: 10000},
		},
		{
			// Chat 上游 prompt=100、cached=300：缓存无法归属，三处都按原始输入记。
			name:  "缓存无法归属",
			usage: &types.Usage{InputTokens: 0, CacheReadInputTokens: 300, InputTotalTokens: 100, UnattributedCacheInput: &unattributed},
			want:  AttemptTokens{Input: 100, InputTotal: 100},
		},
		{
			name:    "总量小于缓存量",
			usage:   &types.Usage{InputTokens: 10, CacheReadInputTokens: 300, InputTotalTokens: 100},
			want:    AttemptTokens{Input: 10, CacheRead: 300, InputTotal: 310},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AttemptNumbers(tt.usage)
			require.False(t, (err != nil) != tt.wantErr, "AttemptNumbers err = %v, wantErr %v", err, tt.wantErr)
			require.False(t, got != tt.want, "AttemptNumbers = %+v, want %+v", got, tt.want)
		})
	}
}

func TestSubsetCacheInput(t *testing.T) {
	if total, unattributed := SubsetCacheInput(10000, 0); total != 0 || unattributed != nil {
		t.Fatalf("无缓存时不保存总量: total=%d unattributed=%v", total, unattributed)
	}
	if total, unattributed := SubsetCacheInput(10000, 3000); total != 10000 || unattributed != nil {
		t.Fatalf("缓存属于输入子集: total=%d unattributed=%v", total, unattributed)
	}
	if total, unattributed := SubsetCacheInput(100, 300); total != 100 || unattributed == nil || *unattributed != 100 {
		t.Fatalf("缓存超过输入: total=%d unattributed=%v", total, unattributed)
	}
}
