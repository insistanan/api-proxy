package logger

import (
	"slices"
	"strings"
	"time"
)

type summaryAccumulator struct {
	summary           RequestStatsSummary
	seenRequestIDs    map[string]struct{}
	durationSum       float64
	firstTokenSum     float64
	tpsSum            float64
	tpsCount          int64
	durationSamples   []float64
	firstTokenSamples []float64
}

func newSummaryAccumulator(from, to int64) summaryAccumulator {
	return summaryAccumulator{
		summary: RequestStatsSummary{
			Duration: (time.Duration(max(to-from, 0)) * time.Millisecond).String(),
		},
		seenRequestIDs: make(map[string]struct{}, 64),
	}
}

func (a *summaryAccumulator) add(requestID string, r *parsedRequestStatRow, normInput int64) {
	a.summary.TotalRequests++
	if requestID != "" {
		a.seenRequestIDs[requestID] = struct{}{}
	}
	if r.success {
		a.summary.TotalSuccess++
	} else {
		a.summary.TotalFailure++
	}
	if r.retried {
		a.summary.TotalRetried++
	}
	a.summary.TotalInputTokens += normInput
	a.summary.TotalOutputTokens += r.outputTokens
	a.summary.TotalCacheCreationTokens += r.cacheCreationTokens
	a.summary.TotalCacheReadTokens += r.cacheReadTokens
	if r.durationMs > 0 {
		a.summary.DurationSamples++
		a.durationSum += r.durationMs
		if r.durationMs > a.summary.MaxDurationMs {
			a.summary.MaxDurationMs = r.durationMs
		}
		a.durationSamples = append(a.durationSamples, r.durationMs)
	}
	if r.firstTokenMs > 0 {
		a.summary.FirstTokenSamples++
		a.firstTokenSum += r.firstTokenMs
		a.firstTokenSamples = append(a.firstTokenSamples, r.firstTokenMs)
	}
	if r.tps > 0 && r.tps <= 2000 && (!r.stream || r.firstTokenMs <= 0 || (r.durationMs-r.firstTokenMs) >= 200) {
		a.tpsSum += r.tps
		a.tpsCount++
	}
}

func (a *summaryAccumulator) finalize() RequestStatsSummary {
	s := a.summary
	s.TotalCalls = int64(len(a.seenRequestIDs))
	if s.TotalRequests > 0 {
		s.AvgSuccessRate = float64(s.TotalSuccess) / float64(s.TotalRequests) * 100
		s.RetryRate = float64(s.TotalRetried) / float64(s.TotalRequests) * 100
	}
	if s.TotalInputTokens > 0 {
		s.CacheHitRate = float64(s.TotalCacheReadTokens) / float64(s.TotalInputTokens) * 100
	}
	if s.DurationSamples > 0 {
		s.AvgDurationMs = a.durationSum / float64(s.DurationSamples)
		s.P50DurationMs, s.P95DurationMs = computeStatsPercentiles(a.durationSamples)
	}
	if s.FirstTokenSamples > 0 {
		s.AvgFirstTokenMs = a.firstTokenSum / float64(s.FirstTokenSamples)
		s.P50FirstTokenMs, s.P95FirstTokenMs = computeStatsPercentiles(a.firstTokenSamples)
	}
	if a.tpsCount > 0 {
		s.AvgTPS = a.tpsSum / float64(a.tpsCount)
	}
	return s
}

func computeStatsPercentiles(samples []float64) (float64, float64) {
	n := len(samples)
	if n == 0 {
		return 0, 0
	}
	slices.Sort(samples)
	p50Idx := (n+1)/2 - 1
	p95Idx := (n*95+99)/100 - 1
	if p50Idx < 0 {
		p50Idx = 0
	}
	if p95Idx >= n {
		p95Idx = n - 1
	}
	return samples[p50Idx], samples[p95Idx]
}

type pointAccumulator struct {
	point           RequestStatsPoint
	durationSum     float64
	durationCount   int64
	firstTokenSum   float64
	firstTokenCount int64
}

func (pa *pointAccumulator) add(parsed *parsedRequestStatRow, normInput int64) {
	pa.point.RequestCount++
	if parsed.success {
		pa.point.SuccessCount++
	}
	pa.point.InputTokens += normInput
	pa.point.OutputTokens += parsed.outputTokens
	pa.point.CacheCreationTokens += parsed.cacheCreationTokens
	pa.point.CacheReadTokens += parsed.cacheReadTokens
	if parsed.retried {
		pa.point.RetriedCount++
	}
	if parsed.durationMs > 0 {
		pa.durationSum += parsed.durationMs
		pa.durationCount++
	}
	if parsed.firstTokenMs > 0 {
		pa.firstTokenSum += parsed.firstTokenMs
		pa.firstTokenCount++
	}
}

func finalizeStatsPoints(pointAccs []pointAccumulator, from, intervalMs int64) []RequestStatsPoint {
	points := make([]RequestStatsPoint, len(pointAccs))
	for i := range pointAccs {
		pa := &pointAccs[i]
		p := pa.point
		p.Timestamp = time.UnixMilli(from + int64(i)*intervalMs)
		if p.RequestCount > 0 {
			p.FailureCount = p.RequestCount - p.SuccessCount
			p.SuccessRate = float64(p.SuccessCount) / float64(p.RequestCount) * 100
		}
		if p.InputTokens > 0 {
			p.CacheHitRate = float64(p.CacheReadTokens) / float64(p.InputTokens) * 100
		}
		if pa.durationCount > 0 {
			p.AvgDurationMs = pa.durationSum / float64(pa.durationCount)
		}
		if pa.firstTokenCount > 0 {
			p.AvgFirstTokenMs = pa.firstTokenSum / float64(pa.firstTokenCount)
		}
		points[i] = p
	}
	return points
}

type dimAccumulator struct {
	requestCount  int64
	successCount  int64
	inputTokens   int64
	outputTokens  int64
	durationSum   float64
	durationCount int64
}

func addDimension(m map[string]*dimAccumulator, name string, r *parsedRequestStatRow, normInput int64) {
	acc := m[name]
	if acc == nil {
		acc = &dimAccumulator{}
		m[name] = acc
	}
	acc.requestCount++
	if r.success {
		acc.successCount++
	}
	acc.inputTokens += normInput
	acc.outputTokens += r.outputTokens
	if r.durationMs > 0 {
		acc.durationSum += r.durationMs
		acc.durationCount++
	}
}

func finalizeDimensions(m map[string]*dimAccumulator, sortBy string) []RequestStatsDimension {
	items := make([]RequestStatsDimension, 0, len(m))
	for name, acc := range m {
		d := RequestStatsDimension{
			Name:         name,
			RequestCount: acc.requestCount,
			SuccessCount: acc.successCount,
			FailureCount: acc.requestCount - acc.successCount,
			InputTokens:  acc.inputTokens,
			OutputTokens: acc.outputTokens,
			TotalTokens:  acc.inputTokens + acc.outputTokens,
		}
		if acc.requestCount > 0 {
			d.SuccessRate = float64(acc.successCount) / float64(acc.requestCount) * 100
		}
		if acc.durationCount > 0 {
			d.AvgDurationMs = acc.durationSum / float64(acc.durationCount)
		}
		items = append(items, d)
	}
	slices.SortFunc(items, func(a, b RequestStatsDimension) int {
		switch sortBy {
		case "failures":
			if a.FailureCount != b.FailureCount {
				return cmpDescInt64(a.FailureCount, b.FailureCount)
			}
			if a.RequestCount != b.RequestCount {
				return cmpDescInt64(a.RequestCount, b.RequestCount)
			}
		case "failureRate":
			ar := 1.0 - float64(a.SuccessCount)/float64(max(a.RequestCount, 1))
			br := 1.0 - float64(b.SuccessCount)/float64(max(b.RequestCount, 1))
			if ar != br {
				return cmpDescFloat64(ar, br)
			}
			if a.RequestCount != b.RequestCount {
				return cmpDescInt64(a.RequestCount, b.RequestCount)
			}
		case "tokens":
			if a.TotalTokens != b.TotalTokens {
				return cmpDescInt64(a.TotalTokens, b.TotalTokens)
			}
		case "duration":
			if a.AvgDurationMs != b.AvgDurationMs {
				return cmpDescFloat64(a.AvgDurationMs, b.AvgDurationMs)
			}
		default:
			if a.RequestCount != b.RequestCount {
				return cmpDescInt64(a.RequestCount, b.RequestCount)
			}
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items
}

func cmpDescInt64(a, b int64) int {
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

func cmpDescFloat64(a, b float64) int {
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}
