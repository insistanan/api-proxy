package metrics

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 默认参数放宽后，Key 级熔断不应再因少量抖动就判定不健康。
func TestMetricsDefaultThresholdsRelaxed(t *testing.T) {
	m := NewMetricsManager()
	t.Cleanup(m.Stop)
	if got := m.GetWindowSize(); got < 20 {
		t.Fatalf("滑动窗口过小: %d", got)
	}
	if got := m.GetFailureThreshold(); got < 0.7 {
		t.Fatalf("失败率阈值过严: %v", got)
	}
}

// 关闭熔断后 IsChannelHealthyWithKeys / ShouldSuspendKey 一律放行，
// 但失败统计仍然照常累计。
func TestMetricsCircuitGateDisablesSuspension(t *testing.T) {
	const baseURL, key = "https://example.test", "sk-test"
	m := NewMetricsManagerWithConfig(20, 0.7)
	t.Cleanup(m.Stop)

	enabled := true
	m.SetCircuitEnabledProvider(func() bool { return enabled })

	for range 30 {
		m.RecordFailure(baseURL, key, 0)
	}
	require.False(t, m.IsChannelHealthyWithKeys(baseURL, []string{key}, 0), "启用熔断且失败率 100% 时应判定不健康")
	require.True(t, m.ShouldSuspendKey(baseURL, key, 0), "启用熔断时应停用该 Key")

	enabled = false
	require.True(t, m.IsChannelHealthyWithKeys(baseURL, []string{key}, 0), "关闭熔断后渠道应始终健康")
	require.False(t, m.ShouldSuspendKey(baseURL, key, 0), "关闭熔断后不应停用 Key")
	// 统计仍然记录，关闭开关不清空计数。
	resp := m.ToResponseMultiURL(0, []string{baseURL}, []string{key}, 0)
	require.False(t, resp.RequestCount != 30 || resp.FailureCount != 30, "关闭熔断不应影响失败统计: %+v", resp)
	// 关闭熔断时不应再对外暴露“已熔断”标记。
	require.False(t, resp.CircuitBrokenAt != nil, "关闭熔断后不应暴露熔断时间: %+v", resp.CircuitBrokenAt)
	for _, km := range resp.KeyMetrics {
		require.False(t, km.CircuitBroken, "关闭熔断后 Key 不应标记为熔断: %+v", km)
	}
}
