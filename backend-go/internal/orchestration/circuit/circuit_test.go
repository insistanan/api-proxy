package circuit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBreakerOpensOnConsecutiveFailures(t *testing.T) {
	b := NewBreaker(Config{FailureThreshold: 4, FailureMergeWindow: -1})
	for i := 0; i < 3; i++ {
		if got := b.Allow(); !got.Allowed {
			t.Fatalf("未达阈值前被拒绝: %+v", got)
		}
		b.RecordFailure()
	}
	// 成功清零连续失败计数，之后的 3 次失败不足阈值。
	b.Allow()
	b.RecordSuccess()
	for i := 0; i < 3; i++ {
		b.Allow()
		b.RecordFailure()
	}
	if got := b.Allow(); !got.Allowed {
		t.Fatalf("成功清零连续失败后不应熔断: %+v", got)
	}
	b.RecordFailure()

	if got := b.Allow(); got.Allowed {
		t.Fatalf("连续失败 4 次后应熔断拒绝: %+v", got)
	}
	snap := b.Snapshot()
	require.False(t, snap.State != StateOpen, "期望 Open，实际 %s", snap.State)
	require.False(t, snap.CooldownRemainingSec <= 0, "Open 状态应报告冷却剩余时间: %+v", snap)
}

func TestBreakerOpensOnErrorRate(t *testing.T) {
	// 默认阈值 0.85 且需至少 20 次请求。用成功穿插把连续失败压在其下，
	// 专门验证错误率分支：19 次请求 16 失败（0.842）不触发，第 20 次失败后
	// 17/20（0.85）才熔断。
	cfg := DefaultConfig()
	cfg.FailureMergeWindow = -1
	b := NewBreaker(cfg)
	fail := func(n int) {
		for i := 0; i < n; i++ {
			b.Allow()
			b.RecordFailure()
		}
	}
	succeed := func() {
		b.Allow()
		b.RecordSuccess()
	}
	fail(6)
	succeed()
	fail(6)
	succeed()
	fail(4)
	succeed()
	if got := b.Allow(); !got.Allowed {
		t.Fatalf("样本不足 %d 不应按错误率熔断: %+v", cfg.MinRequests, got)
	}
	b.RecordFailure()
	if got := b.Allow(); got.Allowed {
		t.Fatalf("错误率 %.2f（%d 请求）应熔断: %+v", cfg.ErrorRateThreshold, cfg.MinRequests, got)
	}
	if b.Snapshot().State != StateOpen {
		t.Fatalf("期望 Open，实际 %s", b.Snapshot().State)
	}
}

func TestBreakerHalfOpenProbeSuccessCloses(t *testing.T) {
	b := NewBreaker(Config{FailureThreshold: 1, Cooldown: 10 * time.Millisecond, SuccessThreshold: 2})
	b.Allow()
	b.RecordFailure()
	time.Sleep(20 * time.Millisecond)

	b.Allow()
	b.RecordSuccess()
	if snap := b.Snapshot(); snap.State != StateHalfOpen {
		t.Fatalf("首次探测成功仍在 HalfOpen: %+v", snap)
	}
	b.Allow()
	b.RecordSuccess()
	snap := b.Snapshot()
	require.False(t, snap.State != StateClosed, "连续成功达到阈值应转 Closed: %+v", snap)
	require.False(t, snap.ConsecutiveFailures != 0 || snap.TotalRequests != 0 || snap.FailedRequests != 0, "恢复后应清零计数: %+v", snap)
}

func TestBreakerHalfOpenProbeFailureReopensAndIgnoresStrayResults(t *testing.T) {
	b := NewBreaker(Config{FailureThreshold: 1, Cooldown: 50 * time.Millisecond})
	b.Allow()
	b.RecordFailure()
	time.Sleep(20 * time.Millisecond)

	b.Allow()
	b.RecordFailure()
	if snap := b.Snapshot(); snap.State != StateOpen {
		t.Fatalf("探测失败应回 Open: %+v", snap)
	}
	// 冷却重新计时：未到期前拒绝，冷却期内的迟到成功/失败不改变状态。
	if got := b.Allow(); got.Allowed {
		t.Fatalf("重新熔断后冷却未到应拒绝: %+v", got)
	}
	b.RecordSuccess()
	b.RecordFailure()
	if snap := b.Snapshot(); snap.State != StateOpen {
		t.Fatalf("冷却期内迟到结果不应改变状态: %+v", snap)
	}
}

func TestManagerDisabledBypassesAll(t *testing.T) {
	m := NewManager(DefaultConfig(), false)
	m.RecordFailure("messages", 0)
	m.RecordFailure("messages", 0)
	if got := m.Allow("messages", 0); !got.Allowed {
		t.Fatalf("禁用时不应熔断: %+v", got)
	}
	if len(m.Snapshot()) != 0 {
		t.Fatalf("禁用时不应创建熔断器: %+v", m.Snapshot())
	}
}

// 默认阈值刻意放宽：上游本身不稳时，几次抖动不应把渠道整体踢出调度。
func TestDefaultConfigRelaxedThresholds(t *testing.T) {
	cfg := DefaultConfig()
	require.False(t, cfg.FailureThreshold < 8, "连续失败阈值过严: %d", cfg.FailureThreshold)
	require.False(t, cfg.ErrorRateThreshold < 0.85, "错误率阈值过严: %v", cfg.ErrorRateThreshold)
	require.False(t, cfg.MinRequests < 20, "最小样本过小: %d", cfg.MinRequests)
	require.False(t, cfg.SuccessThreshold < 3, "半开恢复阈值过小: %d", cfg.SuccessThreshold)
}

// 运行时按协议开关：关闭瞬间清空该协议状态，重新启用后从干净状态开始，
// 避免旧的 Open 冷却继续挡请求。
func TestManagerEnabledProviderTogglesAtRuntime(t *testing.T) {
	enabled := true
	m := NewManager(Config{FailureThreshold: 1, Cooldown: time.Hour}, true)
	m.SetEnabledProvider(func(kind string) bool { return kind == "messages" && enabled })

	m.Allow("messages", 0)
	m.RecordFailure("messages", 0)
	if got := m.Allow("messages", 0); got.Allowed {
		t.Fatalf("启用时应正常熔断: %+v", got)
	}
	// 其他协议不受该协议开关影响：未在 provider 中启用，始终放行。
	if got := m.Allow("chat", 0); !got.Allowed {
		t.Fatalf("未启用熔断的协议应放行: %+v", got)
	}

	enabled = false
	if got := m.Allow("messages", 0); !got.Allowed {
		t.Fatalf("关闭熔断后应立即放行: %+v", got)
	}
	if entries := m.SnapshotForKind("messages"); len(entries) != 0 {
		t.Fatalf("关闭熔断后不应再暴露熔断态: %+v", entries)
	}

	enabled = true
	if got := m.Allow("messages", 0); !got.Allowed {
		t.Fatalf("重新启用后应从未熔断状态开始: %+v", got)
	}
	if snap := m.SnapshotEntry("messages", 0); snap.State != StateClosed {
		t.Fatalf("重新启用后状态应为 Closed: %+v", snap)
	}
	// 重新启用后仍需重新累计失败才熔断，旧的失败不应立刻生效。
	if got := m.Allow("messages", 0); !got.Allowed {
		t.Fatalf("旧失败记录不应在重新启用后触发熔断: %+v", got)
	}
}

func TestManagerIsolatesChannelsAndReset(t *testing.T) {
	m := NewManager(Config{FailureThreshold: 1}, true)
	m.SetChannelName("messages", 0, "商汤")
	m.Allow("messages", 0)
	m.RecordFailure("messages", 0)

	require.True(t, m.Reset("messages", 0), "Reset 已存在的渠道应返回 true")
	require.False(t, m.Reset("messages", 99), "Reset 不存在的渠道应返回 false")
	entries := m.Snapshot()
	require.False(t, len(entries) != 1, "期望 1 条快照: %+v", entries)
	require.False(t, entries[0].ChannelName != "商汤" || entries[0].Kind != "messages" || entries[0].ChannelIndex != 0 || entries[0].Snapshot.State != StateClosed, "重置后快照不正确: %+v", entries[0])

	m.Allow("messages", 0)
	m.RecordFailure("messages", 0)
	if got := m.Allow("messages", 0); got.Allowed {
		t.Fatalf("messages:0 应已熔断: %+v", got)
	}
	if got := m.Allow("messages", 1); !got.Allowed {
		t.Fatalf("messages:1 不应受影响: %+v", got)
	}
	if got := m.Allow("chat", 0); !got.Allowed {
		t.Fatalf("chat:0 不应受影响: %+v", got)
	}
	chat := m.SnapshotForKind("chat")
	require.False(t, len(chat) != 1 || chat[0].Kind != "chat" || chat[0].ChannelIndex != 0 || chat[0].Snapshot.State != StateClosed, "同下标的其他协议不能混入快照: %+v", chat)
	if missing := m.SnapshotForKind("responses"); missing == nil || len(missing) != 0 {
		t.Fatalf("无记录的协议应返回空列表: %#v", missing)
	}
}

func TestBreakerFailureMergeWindow(t *testing.T) {
	b := NewBreaker(Config{
		FailureThreshold:   2,
		FailureMergeWindow: 30 * time.Millisecond,
	})
	// 窗口内的突发连续失败合并为 1 次，不应触发 2 次阈值。
	b.RecordFailure()
	b.RecordFailure()
	b.RecordFailure()
	if snap := b.Snapshot(); snap.State != StateClosed || snap.ConsecutiveFailures != 1 {
		t.Fatalf("窗口内连续失败应合并为 1 次且保持 Closed: %+v", snap)
	}

	// 超过合并窗口后的下一次失败，应计为第 2 次并触发熔断。
	time.Sleep(35 * time.Millisecond)
	b.RecordFailure()
	if snap := b.Snapshot(); snap.State != StateOpen {
		t.Fatalf("超过合并窗口后的第 2 次失败应触发 Open: %+v", snap)
	}
}

func TestBreakerProgressiveCooldown(t *testing.T) {
	b := NewBreaker(Config{
		FailureThreshold:   1,
		Cooldown:           20 * time.Millisecond,
		MaxCooldown:        50 * time.Millisecond,
		SuccessThreshold:   1,
		FailureMergeWindow: -1,
	})
	// 首次熔断：冷却 20ms
	b.RecordFailure()
	require.False(t, b.currentCooldown != 20*time.Millisecond, "首次冷却应为 20ms，实际 %v", b.currentCooldown)

	// 等待到期转 HalfOpen，探测失败 -> 翻倍为 40ms
	time.Sleep(25 * time.Millisecond)
	if res := b.Allow(); !res.Allowed || res.State != StateHalfOpen {
		t.Fatalf("冷却到期应进入 HalfOpen 并放行探测: %+v", res)
	}
	b.RecordFailure()
	require.False(t, b.currentCooldown != 40*time.Millisecond, "首次探测失败后冷却应翻倍为 40ms，实际 %v", b.currentCooldown)

	// 25ms 内不应转 HalfOpen（冷却已变为 40ms）
	time.Sleep(25 * time.Millisecond)
	if res := b.Allow(); res.Allowed {
		t.Fatalf("40ms 冷却未到期不应放行: %+v", res)
	}

	// 再等 20ms 到期后探测再次失败 -> 翻倍受限于 MaxCooldown=50ms
	time.Sleep(20 * time.Millisecond)
	if res := b.Allow(); !res.Allowed || res.State != StateHalfOpen {
		t.Fatalf("40ms 冷却到期应进入 HalfOpen: %+v", res)
	}
	b.RecordFailure()
	require.False(t, b.currentCooldown != 50*time.Millisecond, "二次探测失败后冷却应封顶 50ms，实际 %v", b.currentCooldown)

	// 等 55ms 到期后探测成功 -> 恢复 Closed 并重置 currentCooldown 为 20ms
	time.Sleep(55 * time.Millisecond)
	if res := b.Allow(); !res.Allowed || res.State != StateHalfOpen {
		t.Fatalf("50ms 冷却到期应进入 HalfOpen: %+v", res)
	}
	b.RecordSuccess()
	if snap := b.Snapshot(); snap.State != StateClosed {
		t.Fatalf("探测成功后应恢复 Closed: %+v", snap)
	}
	require.False(t, b.currentCooldown != 20*time.Millisecond, "恢复后冷却应重置为 20ms，实际 %v", b.currentCooldown)
}

func TestBreakerAllowFallbackProbe(t *testing.T) {
	b := NewBreaker(Config{
		FailureThreshold:   1,
		Cooldown:           10 * time.Second,
		SuccessThreshold:   1,
		FailureMergeWindow: -1,
	})
	b.RecordFailure()
	if res := b.Allow(); res.Allowed {
		t.Fatalf("Open 冷却期内普通 Allow 应拒绝: %+v", res)
	}

	// 兜底探测应放行至多 1 个并发探测
	probe1 := b.AllowFallbackProbe()
	require.False(t, !probe1.Allowed || !probe1.Probe, "首个兜底探测应被放行: %+v", probe1)
	probe2 := b.AllowFallbackProbe()
	require.False(t, probe2.Allowed, "已有在途兜底探测时第二个应被拒绝: %+v", probe2)

	// 兜底探测失败：释放名额但不重置/延长状态，仍为 Open
	b.RecordFailureGeneration(probe1.Generation)
	if snap := b.Snapshot(); snap.State != StateOpen || snap.HalfOpenInFlight != 0 {
		t.Fatalf("兜底探测失败后应保持 Open 且释放名额: %+v", snap)
	}

	// 再次发起兜底探测并成功 -> 熔断恢复 Closed
	probe3 := b.AllowFallbackProbe()
	require.False(t, !probe3.Allowed || !probe3.Probe, "释放名额后应允许新的兜底探测: %+v", probe3)
	b.RecordSuccessGeneration(probe3.Generation)
	if snap := b.Snapshot(); snap.State != StateClosed {
		t.Fatalf("兜底探测成功后应恢复 Closed: %+v", snap)
	}
}
