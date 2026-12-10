package main

import (
	"github.com/stretchr/testify/require"
	"math"
	"runtime/debug"
	"testing"
)

const (
	baselineMemoryLimit = 1 << 30
	baselineGCPercent   = 100
)

func TestTuneRuntimeMemory(t *testing.T) {
	tests := []struct {
		name            string
		memoryLimitEnv  string
		gcPercentEnv    string
		wantMemoryLimit int64
		wantGCPercent   int
		wantErr         bool
	}{
		{"未配置时用默认值", "", "", defaultMemoryLimitBytes, defaultGCPercent, false},
		{"环境变量中的值显式生效", "512MiB", "200", 512 << 20, 200, false},
		{"纯字节数与 off", "1048576", "off", 1 << 20, -1, false},
		{"KiB 与零百分比", "64KiB", "0", 64 << 10, 0, false},
		{"B 后缀与负百分比", "2048B", "-1", 2048, -1, false},
		{"GOMEMLIMIT off 关闭软上限", "off", "", math.MaxInt64, defaultGCPercent, false},
		{"GOMEMLIMIT 非法拒绝启动", "128MB", "", baselineMemoryLimit, baselineGCPercent, true},
		{"GOMEMLIMIT 为负拒绝启动", "-1", "", baselineMemoryLimit, baselineGCPercent, true},
		{"GOGC 非法拒绝启动", "", "fast", baselineMemoryLimit, baselineGCPercent, true},
		{"GOGC 小数拒绝启动", "128MiB", "50.5", baselineMemoryLimit, baselineGCPercent, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GOMEMLIMIT", tt.memoryLimitEnv)
			t.Setenv("GOGC", tt.gcPercentEnv)

			previousLimit := debug.SetMemoryLimit(baselineMemoryLimit)
			previousPercent := debug.SetGCPercent(baselineGCPercent)
			t.Cleanup(func() {
				debug.SetMemoryLimit(previousLimit)
				debug.SetGCPercent(previousPercent)
			})

			err := tuneRuntimeMemory()
			if tt.wantErr {
				require.Falsef(t, err == nil, "期望解析失败，实际应用了 %q / %q", tt.memoryLimitEnv, tt.gcPercentEnv)
				if got := debug.SetMemoryLimit(-1); got != baselineMemoryLimit {
					t.Fatalf("解析失败时内存上限被改为 %d，期望保持 %d", got, baselineMemoryLimit)
				}
				if got := debug.SetGCPercent(baselineGCPercent); got != baselineGCPercent {
					t.Fatalf("解析失败时 GC 百分比被改为 %d，期望保持 %d", got, baselineGCPercent)
				}
				return
			}
			require.False(t, err != nil, "解析失败: %v", err)
			if got := debug.SetMemoryLimit(-1); got != tt.wantMemoryLimit {
				t.Fatalf("内存上限为 %d，期望 %d", got, tt.wantMemoryLimit)
			}
			if got := debug.SetGCPercent(tt.wantGCPercent); got != tt.wantGCPercent {
				t.Fatalf("GC 百分比为 %d，期望 %d", got, tt.wantGCPercent)
			}
		})
	}
}
