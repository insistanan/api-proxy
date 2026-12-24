package metrics

import (
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

// 历史数据查询方法（用于图表可视化）

// HistoryDataPoint 历史数据点（用于时间序列图表）
type HistoryDataPoint struct {
	Timestamp    time.Time `json:"timestamp"`
	RequestCount int64     `json:"requestCount"`
	SuccessCount int64     `json:"successCount"`
	FailureCount int64     `json:"failureCount"`
	SuccessRate  float64   `json:"successRate"`
}

// KeyHistoryDataPoint Key 级别历史数据点（包含 Token 和 Cache 数据）
type KeyHistoryDataPoint struct {
	HistoryDataPoint
	InputTokens              int64  `json:"inputTokens"`
	OutputTokens             int64  `json:"outputTokens"`
	CacheCreationInputTokens int64  `json:"cacheCreationTokens"`
	CacheReadInputTokens     int64  `json:"cacheReadTokens"`
	Model                    string `json:"model"`
	// TotalInputTokens 是桶内逐条归一后的输入总量，供 CacheHitRate 与前端跨桶加权使用；
	// InputTokens 仍是上游原值，两种上游混在一个桶里时不能再拿它当分母。
	TotalInputTokens int64   `json:"totalInputTokens"`
	CacheHitRate     float64 `json:"cacheHitRate"`
}

type historyWindow struct {
	start, end time.Time
	interval   time.Duration
	count      int
}

func newHistoryWindow(duration, interval time.Duration) historyWindow {
	now := time.Now()
	return historyWindow{
		start:    now.Add(-duration).Truncate(interval),
		end:      now.Truncate(interval).Add(interval),
		interval: interval,
		count:    max(1, int(duration/interval)) + 1,
	}
}

// 渠道历史包含起点，Key 和全局历史不包含；三个接口都排除终点。
func (w historyWindow) index(stamp time.Time, includeStart bool) int {
	if stamp.Before(w.start) || (!includeStart && stamp.Equal(w.start)) || !stamp.Before(w.end) {
		return -1
	}
	offset := stamp.Sub(w.start) / w.interval
	if offset < 0 || int64(offset) >= int64(w.count) {
		return -1
	}
	return int(offset)
}

func (p *HistoryDataPoint) record(success bool) {
	p.RequestCount++
	if success {
		p.SuccessCount++
	} else {
		p.FailureCount++
	}
}

func (p *HistoryDataPoint) finish(stamp time.Time) {
	p.Timestamp = stamp
	p.SuccessRate = historyPercent(p.SuccessCount, p.RequestCount)
}

func historyPercent(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

// historySince 在有序历史中直接定位下界，保持模型首次出现的顺序。
// 时间乱序时仍交给 window.index 逐条判断，不能按固定回拨幅度丢弃有效记录。
func (key *KeyMetrics) historySince(start time.Time) []RequestRecord {
	history := key.requestHistory
	if key.lastInversion > 0 || len(history) == 0 || !history[0].Timestamp.Before(start) {
		return history
	}
	first := sort.Search(len(history), func(i int) bool { return !history[i].Timestamp.Before(start) })
	return history[first:]
}

// GetHistoricalStatsMultiURL 按桶起点展示渠道历史。
func (m *MetricsManager) GetHistoricalStatsMultiURL(baseURLs []string, activeKeys []string, channelIndex int, duration, interval time.Duration) []HistoryDataPoint {
	if interval <= 0 || duration <= 0 || len(baseURLs) == 0 {
		return []HistoryDataPoint{}
	}
	window := newHistoryWindow(duration, interval)
	points := make([]HistoryDataPoint, window.count)
	m.mu.RLock()
	for _, key := range m.existingKeyMetrics(baseURLs, activeKeys, channelIndex) {
		for _, record := range key.historySince(window.start) {
			if index := window.index(record.Timestamp, true); index >= 0 {
				points[index].record(record.Success)
			}
		}
	}
	m.mu.RUnlock()
	for i := range points {
		points[i].finish(window.start.Add(time.Duration(i) * interval))
	}
	return points
}

// GetKeyHistoricalStatsMultiURL 按桶终点展示单个 Key 的多 URL 历史。
func (m *MetricsManager) GetKeyHistoricalStatsMultiURL(baseURLs []string, apiKey string, channelIndex int, duration, interval time.Duration) []KeyHistoryDataPoint {
	if interval <= 0 || duration <= 0 || len(baseURLs) == 0 {
		return []KeyHistoryDataPoint{}
	}
	window := newHistoryWindow(duration, interval)
	buckets := make([]struct {
		usage      GlobalHistoryDataPoint
		models     []string
		cacheInput int64
	}, window.count)
	m.mu.RLock()
	for _, key := range m.existingKeyMetrics(baseURLs, []string{apiKey}, channelIndex) {
		for _, record := range key.historySince(window.start) {
			index := window.index(record.Timestamp, false)
			if index < 0 {
				continue
			}
			bucket := &buckets[index]
			bucket.usage.addRecord(record)
			bucket.cacheInput += observedCacheInput(record)
			if record.Model != "" {
				bucket.models = append(bucket.models, record.Model)
			}
		}
	}
	m.mu.RUnlock()
	points := make([]KeyHistoryDataPoint, window.count)
	for i, bucket := range buckets {
		b := bucket.usage
		b.finish(window.start.Add(time.Duration(i+1) * interval))
		points[i] = KeyHistoryDataPoint{
			HistoryDataPoint:         b.HistoryDataPoint,
			InputTokens:              b.InputTokens,
			OutputTokens:             b.OutputTokens,
			CacheCreationInputTokens: b.CacheCreationTokens,
			CacheReadInputTokens:     b.CacheReadTokens,
			Model:                    strings.Join(utils.DedupeStrings(bucket.models), ", "),
			TotalInputTokens:         bucket.cacheInput,
			CacheHitRate:             historyPercent(b.CacheReadTokens, bucket.cacheInput),
		}
	}
	return points
}

// 全局统计数据结构和方法（用于全局流量统计图表）

// GlobalHistoryDataPoint 全局历史数据点（含 Token 数据）。
type GlobalHistoryDataPoint struct {
	HistoryDataPoint
	InputTokens         int64 `json:"inputTokens"`
	OutputTokens        int64 `json:"outputTokens"`
	CacheCreationTokens int64 `json:"cacheCreationTokens"`
	CacheReadTokens     int64 `json:"cacheReadTokens"`
}

// GlobalStatsSummary 全局统计汇总。
type GlobalStatsSummary struct {
	TotalRequests            int64   `json:"totalRequests"`
	TotalSuccess             int64   `json:"totalSuccess"`
	TotalFailure             int64   `json:"totalFailure"`
	TotalInputTokens         int64   `json:"totalInputTokens"`
	TotalOutputTokens        int64   `json:"totalOutputTokens"`
	TotalCacheCreationTokens int64   `json:"totalCacheCreationTokens"`
	TotalCacheReadTokens     int64   `json:"totalCacheReadTokens"`
	AvgSuccessRate           float64 `json:"avgSuccessRate"`
	Duration                 string  `json:"duration"`
}

// GlobalStatsHistoryResponse 全局统计响应
type GlobalStatsHistoryResponse struct {
	DataPoints []GlobalHistoryDataPoint `json:"dataPoints"`
	Summary    GlobalStatsSummary       `json:"summary"`
}

func observedCacheInput(record RequestRecord) int64 {
	return tokenusage.ObservedInputTokens(
		record.InputTotalTokens, record.InputTokens, record.CacheReadInputTokens, record.CacheCreationInputTokens)
}

func (p *GlobalHistoryDataPoint) addRecord(record RequestRecord) {
	p.record(record.Success)
	p.InputTokens += record.InputTokens
	p.OutputTokens += record.OutputTokens
	p.CacheCreationTokens += record.CacheCreationInputTokens
	p.CacheReadTokens += record.CacheReadInputTokens
}

// GetGlobalHistoricalStatsWithTokens 聚合所有 Key 的请求与用量，汇总取自同一组桶。
func (m *MetricsManager) GetGlobalHistoricalStatsWithTokens(duration, interval time.Duration) GlobalStatsHistoryResponse {
	summary := GlobalStatsSummary{Duration: duration.String()}
	if interval <= 0 || duration <= 0 {
		return GlobalStatsHistoryResponse{DataPoints: []GlobalHistoryDataPoint{}, Summary: summary}
	}
	window := newHistoryWindow(duration, interval)
	points := make([]GlobalHistoryDataPoint, window.count)
	m.mu.RLock()
	for _, key := range m.keyMetrics {
		for _, record := range key.historySince(window.start) {
			if index := window.index(record.Timestamp, false); index >= 0 {
				points[index].addRecord(record)
			}
		}
	}
	m.mu.RUnlock()
	for i := range points {
		point := &points[i]
		point.finish(window.start.Add(time.Duration(i+1) * interval))
		summary.TotalRequests += point.RequestCount
		summary.TotalSuccess += point.SuccessCount
		summary.TotalFailure += point.FailureCount
		summary.TotalInputTokens += point.InputTokens
		summary.TotalOutputTokens += point.OutputTokens
		summary.TotalCacheCreationTokens += point.CacheCreationTokens
		summary.TotalCacheReadTokens += point.CacheReadTokens
	}
	summary.AvgSuccessRate = historyPercent(summary.TotalSuccess, summary.TotalRequests)
	return GlobalStatsHistoryResponse{DataPoints: points, Summary: summary}
}

// CalculateTodayDuration 计算"今日"时间范围（从今天 0 点到现在）
func CalculateTodayDuration() time.Duration {
	now := time.Now()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return now.Sub(startOfDay)
}

// 渠道实时活跃度数据（用于渐变背景显示）

// ActivitySegment 活跃度分段数据（每 6 秒一段）
type ActivitySegment struct {
	RequestCount int64 `json:"requestCount"`
	SuccessCount int64 `json:"successCount"`
	FailureCount int64 `json:"failureCount"`
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
}

// ChannelRecentActivity 渠道最近活跃度数据
type ChannelRecentActivity struct {
	ChannelIndex int               `json:"channelIndex"`
	Segments     []ActivitySegment `json:"segments"` // 150 段，每段 6 秒，从旧到新（共 15 分钟）
	RPM          float64           `json:"rpm"`      // 15分钟平均 RPM
	TPM          float64           `json:"tpm"`      // 15分钟平均 TPM
}

// GetRecentActivityMultiURL 按 6 秒分段统计最近 15 分钟，包含当前未结束的分段。
func (m *MetricsManager) GetRecentActivityMultiURL(channelIndex int, baseURLs []string, activeKeys []string) *ChannelRecentActivity {
	return m.recentActivity(channelIndex, baseURLs, activeKeys, true)
}

// GetNonemptyRecentActivityMultiURL 供只显示有记录渠道的看板区块使用。
func (m *MetricsManager) GetNonemptyRecentActivityMultiURL(channelIndex int, baseURLs []string, activeKeys []string) *ChannelRecentActivity {
	return m.recentActivity(channelIndex, baseURLs, activeKeys, false)
}

func (m *MetricsManager) recentActivity(channelIndex int, baseURLs []string, activeKeys []string, includeEmpty bool) *ChannelRecentActivity {
	const segmentDuration = 6 * time.Second
	const numSegments = 150
	const duration = numSegments * segmentDuration

	var activity *ChannelRecentActivity
	if includeEmpty {
		activity = &ChannelRecentActivity{ChannelIndex: channelIndex, Segments: make([]ActivitySegment, numSegments)}
	}
	if len(baseURLs) == 0 || len(activeKeys) == 0 {
		return activity
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	segmentSeconds := int64(segmentDuration / time.Second)
	end := time.Unix((time.Now().Unix()/segmentSeconds+1)*segmentSeconds, 0)
	window := historyWindow{start: end.Add(-duration), end: end, interval: segmentDuration, count: numSegments}
	var totalRequests, totalOutputTokens int64
	for _, key := range m.existingKeyMetrics(baseURLs, activeKeys, channelIndex) {
		for _, record := range key.historySince(window.start) {
			index := window.index(record.Timestamp, true)
			if index < 0 {
				continue
			}
			if activity == nil {
				activity = &ChannelRecentActivity{ChannelIndex: channelIndex, Segments: make([]ActivitySegment, numSegments)}
			}
			segment := &activity.Segments[index]
			segment.RequestCount++
			if record.Success {
				segment.SuccessCount++
			} else {
				segment.FailureCount++
			}
			segment.InputTokens += record.InputTokens
			segment.OutputTokens += record.OutputTokens
			totalRequests++
			totalOutputTokens += record.OutputTokens
		}
	}
	if activity == nil {
		return nil
	}
	activity.RPM = float64(totalRequests) / duration.Minutes()
	// TPM 只计输出（含思考），输入用量仍保留在各分段中。
	activity.TPM = float64(totalOutputTokens) / duration.Minutes()
	return activity
}
