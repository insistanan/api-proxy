package metrics

import (
	"math"
	"slices"
	"time"
)

// updateProfileWithSnapshot 用快照数据更新画像
func (pm *ProfileManager) updateProfileWithSnapshot(profile *PerformanceProfile, snapshot *PerformanceSnapshot, outcome RequestOutcome) {
	pm.updateProfileLockedWithActiveDec(profile, snapshot, outcome, time.Now(), false)
}

func (pm *ProfileManager) updateProfileLockedWithActiveDec(profile *PerformanceProfile, snapshot *PerformanceSnapshot, outcome RequestOutcome, now time.Time, decActive bool) {
	profile.mu.Lock()
	defer profile.mu.Unlock()

	if decActive && profile.ActiveRequests > 0 {
		profile.ActiveRequests--
	}

	// 更新 TPS（通过 tpsHead 滑动，必要时再原地压实，避免持续重分配）
	profile.tpsTimestamps = append(profile.tpsTimestamps, now)
	cutoff := now.Add(-1 * time.Minute)
	validIdx := profile.tpsHead
	for validIdx < len(profile.tpsTimestamps) && !profile.tpsTimestamps[validIdx].After(cutoff) {
		validIdx++
	}
	profile.tpsHead = validIdx
	if profile.tpsHead >= 64 && profile.tpsHead*2 >= len(profile.tpsTimestamps) {
		n := copy(profile.tpsTimestamps, profile.tpsTimestamps[profile.tpsHead:])
		clear(profile.tpsTimestamps[n:])
		profile.tpsTimestamps = profile.tpsTimestamps[:n]
		profile.tpsHead = 0
	}
	activeTPS := profile.tpsTimestamps[profile.tpsHead:]

	// 计算 TPS
	if len(activeTPS) > 0 {
		duration := now.Sub(activeTPS[0]).Seconds()
		if duration > 0 {
			tps := float64(len(activeTPS)) / duration
			profile.RecentTPS = tps
			profile.LastTPSUpdate = now

			// 更新峰值
			if tps > profile.Peak1MinTPS {
				profile.Peak1MinTPS = tps
			}
			if tps > profile.Peak5MinTPS {
				profile.Peak5MinTPS = tps
			}
		}
	}

	if outcome != RequestOutcomeNeutral {
		// 更新成功率（最近100次，环形覆写 + 增量失败计数）
		if !profile.recentInit {
			profile.recentFailures = countFailures(profile.recentResults)
			profile.recentPos = 0
			profile.recentInit = true
		}
		if len(profile.recentResults) < 100 {
			profile.recentResults = append(profile.recentResults, snapshot.Success)
			if !snapshot.Success {
				profile.recentFailures++
			}
		} else {
			old := profile.recentResults[profile.recentPos]
			profile.recentResults[profile.recentPos] = snapshot.Success
			profile.recentPos++
			if profile.recentPos >= 100 {
				profile.recentPos = 0
			}
			if !old {
				profile.recentFailures--
			}
			if !snapshot.Success {
				profile.recentFailures++
			}
		}
		recentSuccessCount := len(profile.recentResults) - profile.recentFailures
		profile.RecentSuccessRate = float64(recentSuccessCount) / float64(len(profile.recentResults)) * 100
	}

	maxSamples := profile.sampleWindowSize
	if maxSamples <= 0 {
		maxSamples = 1000
	}

	// 更新延迟指标（只记录成功的请求）
	if outcome == RequestOutcomeSuccess {
		// TTFB
		if snapshot.TTFBMs > 0 {
			profile.ttfbSamples, profile.ttfbPos, profile.ttfbSum, profile.ttfbInit = pushRingSample(
				profile.ttfbSamples, profile.ttfbPos, profile.ttfbSum, profile.ttfbInit, snapshot.TTFBMs, maxSamples,
			)
			profile.AvgTTFB = profile.ttfbSum / float64(len(profile.ttfbSamples))
		}

		if snapshot.TotalDurationMs > 0 {
			profile.responseTimeSamples, profile.respPos, profile.respSum, profile.respInit = pushRingSample(
				profile.responseTimeSamples, profile.respPos, profile.respSum, profile.respInit, snapshot.TotalDurationMs, maxSamples,
			)
			profile.AvgResponseTime = profile.respSum / float64(len(profile.responseTimeSamples))
			profile.latencyDirty = true
		}

		if snapshot.TokenSpeed > 0 {
			profile.pushTokenSpeedLocked(snapshot.TokenSpeed, maxSamples)
		}
	}
}

func pushRingSample(samples []float64, pos int, sum float64, initialized bool, value float64, maxSamples int) ([]float64, int, float64, bool) {
	if !initialized {
		sum = 0
		for _, v := range samples {
			sum += v
		}
		pos = 0
		initialized = true
	}
	if len(samples) < maxSamples {
		samples = append(samples, value)
		sum += value
		return samples, pos, sum, initialized
	}
	if pos >= len(samples) {
		pos = 0
	}
	old := samples[pos]
	samples[pos] = value
	pos++
	if pos >= len(samples) {
		pos = 0
		// 每满一圈重算一次累计和，防止长时间运行浮点误差漂移。
		sum = 0
		for _, v := range samples {
			sum += v
		}
	} else {
		sum += value - old
	}
	return samples, pos, sum, initialized
}

func (p *PerformanceProfile) pushTokenSpeedLocked(value float64, maxSamples int) {
	if !p.speedInit {
		p.speedSum = 0
		if len(p.tokenSpeedSamples) > 0 {
			minV, maxV := p.tokenSpeedSamples[0], p.tokenSpeedSamples[0]
			for _, v := range p.tokenSpeedSamples {
				p.speedSum += v
				if v < minV {
					minV = v
				}
				if v > maxV {
					maxV = v
				}
			}
			p.MinTokenSpeed, p.MaxTokenSpeed = minV, maxV
		}
		p.speedPos = 0
		p.speedInit = true
	}
	if len(p.tokenSpeedSamples) < maxSamples {
		p.tokenSpeedSamples = append(p.tokenSpeedSamples, value)
		p.speedSum += value
		if len(p.tokenSpeedSamples) == 1 {
			p.MinTokenSpeed, p.MaxTokenSpeed = value, value
		} else {
			if value < p.MinTokenSpeed {
				p.MinTokenSpeed = value
			}
			if value > p.MaxTokenSpeed {
				p.MaxTokenSpeed = value
			}
		}
		p.AvgTokenSpeed = p.speedSum / float64(len(p.tokenSpeedSamples))
		return
	}
	if p.speedPos >= len(p.tokenSpeedSamples) {
		p.speedPos = 0
	}
	old := p.tokenSpeedSamples[p.speedPos]
	p.tokenSpeedSamples[p.speedPos] = value
	p.speedPos++
	if p.speedPos >= len(p.tokenSpeedSamples) {
		p.speedPos = 0
		sum := 0.0
		for _, v := range p.tokenSpeedSamples {
			sum += v
		}
		p.speedSum = sum
	} else {
		p.speedSum += value - old
	}
	if value < p.MinTokenSpeed {
		p.MinTokenSpeed = value
	} else if old <= p.MinTokenSpeed {
		p.MinTokenSpeed = slices.Min(p.tokenSpeedSamples)
	}
	if value > p.MaxTokenSpeed {
		p.MaxTokenSpeed = value
	} else if old >= p.MaxTokenSpeed {
		p.MaxTokenSpeed = slices.Max(p.tokenSpeedSamples)
	}
	p.AvgTokenSpeed = p.speedSum / float64(len(p.tokenSpeedSamples))
}

// backgroundScoreUpdater 后台定期更新健康评分
func (pm *ProfileManager) backgroundScoreUpdater() {
	defer close(pm.doneCh)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	lastUpdate := time.Now()

	for {
		select {
		case <-pm.stopCh:
			return
		case now := <-ticker.C:
			if now.Sub(lastUpdate) >= pm.updateInterval() {
				pm.updateAllScores()
				lastUpdate = now
			}
		}
	}
}

// updateAllScores 更新所有渠道的健康评分
func (pm *ProfileManager) updateAllScores() {
	pm.mu.Lock()
	pm.pruneLocked(time.Now(), false)
	profiles := make([]*PerformanceProfile, 0, len(pm.profiles))
	for _, p := range pm.profiles {
		profiles = append(profiles, p)
	}
	pm.mu.Unlock()

	for _, profile := range profiles {
		pm.calculateHealthScore(profile)
	}
}

// calculateHealthScore 计算健康评分（0-100）
func (pm *ProfileManager) calculateHealthScore(profile *PerformanceProfile) {
	profile.mu.Lock()
	defer profile.mu.Unlock()

	profile.refreshLatencyPercentilesLocked()
	now := time.Now()

	// 成功率 40%，延迟 30%，生成速度与吞吐量各 15%；无样本时给中性分。
	// 保持延迟子项先相加的顺序，避免改变浮点舍入。
	score := profile.RecentSuccessRate*0.4 +
		(latencyScore(profile.AvgTTFB, 500, 1000, 2000) + latencyScore(profile.P95Latency, 2000, 5000, 10000)) +
		throughputScore(profile.AvgTokenSpeed, 10, 30, 50) +
		throughputScore(profile.RecentTPS, 1, 5, 10)

	// 惩罚因子：活跃请求过多时降分
	if profile.ActiveRequests > 20 {
		overloadPenalty := math.Min(20.0, float64(profile.ActiveRequests-20)*0.5)
		score -= overloadPenalty
	}

	// 确保分数在 0-100 范围内
	score = math.Max(0, math.Min(100, score))

	profile.HealthScore = score
	profile.LastScoreUpdate = now

	// 自动分级
	profile.PerformanceTier = calculateTierFromScore(score)
}

func latencyScore(value, low, middle, high float64) float64 {
	switch {
	case !(value > 0):
		return 10
	case value < low:
		return 15
	case value < middle:
		return 15 - (value-low)/(middle-low)*5
	case value < high:
		return 10 - (value-middle)/(high-middle)*5
	default:
		return math.Max(0, 5-(value-high)/(high-middle))
	}
}

func throughputScore(value, low, middle, high float64) float64 {
	switch {
	case !(value > 0):
		return 8
	case value >= high:
		return 15
	case value >= middle:
		return 10 + (value-middle)/(high-middle)*5
	case value >= low:
		return 5 + (value-low)/(middle-low)*5
	default:
		return value / low * 5
	}
}

func calculateTierFromScore(score float64) string {
	switch {
	case score >= 90:
		return "S"
	case score >= 75:
		return "A"
	case score >= 60:
		return "B"
	case score >= 40:
		return "C"
	default:
		return "D"
	}
}

// ============== 统计辅助函数 ==============

func appendProfileSample(samples []float64, value float64, maximum int) []float64 {
	if len(samples) < maximum {
		return append(samples, value)
	}
	if maximum <= 0 {
		return samples[:0]
	}
	copy(samples, samples[1:])
	samples[len(samples)-1] = value
	return samples
}

// latencyPercentiles 共用一份排序副本，不改变按请求时间排列的采样窗口。
func latencyPercentiles(samples []float64) (p50, p95, p99 float64) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	return sorted[int(float64(len(sorted))*0.50)],
		sorted[int(float64(len(sorted))*0.95)],
		sorted[int(float64(len(sorted))*0.99)]
}
