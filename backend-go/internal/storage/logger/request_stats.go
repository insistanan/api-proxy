// 请求统计：筛选、聚合、分位与维度汇总。

package logger

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// RequestStatsFilter 与请求日志共用筛选口径，统计对象是一行一次上游尝试。
type RequestStatsFilter struct {
	From          int64
	To            int64
	APIType       string
	Channel       string
	Model         string
	Status        string
	ErrorType     string
	Upstream      string
	KeyMask       string
	Search        string
	DimensionSort string
}

type RequestStatsPoint struct {
	Timestamp           time.Time `json:"timestamp"`
	RequestCount        int64     `json:"requestCount"`
	SuccessCount        int64     `json:"successCount"`
	FailureCount        int64     `json:"failureCount"`
	SuccessRate         float64   `json:"successRate"`
	InputTokens         int64     `json:"inputTokens"`
	OutputTokens        int64     `json:"outputTokens"`
	CacheCreationTokens int64     `json:"cacheCreationTokens"`
	CacheReadTokens     int64     `json:"cacheReadTokens"`
	// CacheHitRate 由桶内逐条归一后的输入总量算出；桶里可能混有两种上游口径，
	// 前端不能再拿原始 inputTokens/cacheReadTokens 重算。
	CacheHitRate    float64 `json:"cacheHitRate"`
	RetriedCount    int64   `json:"retriedCount"`
	AvgDurationMs   float64 `json:"avgDurationMs"`
	AvgFirstTokenMs float64 `json:"avgFirstTokenMs"`
}

type RequestStatsSummary struct {
	TotalRequests            int64   `json:"totalRequests"`
	TotalCalls               int64   `json:"totalCalls"`
	TotalSuccess             int64   `json:"totalSuccess"`
	TotalFailure             int64   `json:"totalFailure"`
	TotalRetried             int64   `json:"totalRetried"`
	RetryRate                float64 `json:"retryRate"`
	TotalInputTokens         int64   `json:"totalInputTokens"`
	TotalOutputTokens        int64   `json:"totalOutputTokens"`
	TotalCacheCreationTokens int64   `json:"totalCacheCreationTokens"`
	TotalCacheReadTokens     int64   `json:"totalCacheReadTokens"`
	AvgSuccessRate           float64 `json:"avgSuccessRate"`
	CacheHitRate             float64 `json:"cacheHitRate"`
	AvgDurationMs            float64 `json:"avgDurationMs"`
	P50DurationMs            float64 `json:"p50DurationMs"`
	P95DurationMs            float64 `json:"p95DurationMs"`
	MaxDurationMs            float64 `json:"maxDurationMs"`
	AvgFirstTokenMs          float64 `json:"avgFirstTokenMs"`
	P50FirstTokenMs          float64 `json:"p50FirstTokenMs"`
	P95FirstTokenMs          float64 `json:"p95FirstTokenMs"`
	AvgTPS                   float64 `json:"avgTps"`
	DurationSamples          int64   `json:"durationSamples"`
	FirstTokenSamples        int64   `json:"firstTokenSamples"`
	Duration                 string  `json:"duration"`
}

type RequestStatsDimension struct {
	Name          string  `json:"name"`
	RequestCount  int64   `json:"requestCount"`
	SuccessCount  int64   `json:"successCount"`
	FailureCount  int64   `json:"failureCount"`
	InputTokens   int64   `json:"inputTokens"`
	OutputTokens  int64   `json:"outputTokens"`
	AvgDurationMs float64 `json:"avgDurationMs"`
	TotalTokens   int64   `json:"totalTokens"`
	SuccessRate   float64 `json:"successRate"`
}

type RequestStatsFacets struct {
	Channels []string `json:"channels"`
	Models   []string `json:"models"`
}

type RequestStatsResult struct {
	From            time.Time               `json:"from"`
	To              time.Time               `json:"to"`
	Interval        string                  `json:"interval"`
	RetentionDays   int                     `json:"retentionDays"`
	Summary         RequestStatsSummary     `json:"summary"`
	PreviousSummary *RequestStatsSummary    `json:"previousSummary,omitempty"`
	DataPoints      []RequestStatsPoint     `json:"dataPoints"`
	Channels        []RequestStatsDimension `json:"channels"`
	Models          []RequestStatsDimension `json:"models"`
	Errors          []RequestStatsDimension `json:"errors"`
	Protocols       []RequestStatsDimension `json:"protocols"`
	Statuses        []RequestStatsDimension `json:"statuses"`
	Upstreams       []RequestStatsDimension `json:"upstreams"`
	Keys            []RequestStatsDimension `json:"keys"`
	Facets          RequestStatsFacets      `json:"facets"`
}

// normalizedInputSQL 把单条日志的 inputTokens 归一成“输入总量”，与
// tokenusage.TotalInputTokens 同口径：缓存读取大于 input 时 input 只是未缓存余量，
// 三者求和；否则 input 已含缓存，取 input 与 read+creation 的较大者兜底。
// 必须逐条求值再 SUM，直接对汇总值套公式会把两种上游混在一起算错。
const normalizedInputSQL = `COALESCE(json_extract(payload_json, '$.inputTotalTokens'), CASE
		WHEN COALESCE(CAST(json_extract(payload_json, '$.cacheReadTokens') AS INTEGER), 0)
			> COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0)
		THEN COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0)
			+ COALESCE(CAST(json_extract(payload_json, '$.cacheReadTokens') AS INTEGER), 0)
			+ COALESCE(CAST(json_extract(payload_json, '$.cacheCreationTokens') AS INTEGER), 0)
		ELSE MAX(
			COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0),
			COALESCE(CAST(json_extract(payload_json, '$.cacheReadTokens') AS INTEGER), 0)
				+ COALESCE(CAST(json_extract(payload_json, '$.cacheCreationTokens') AS INTEGER), 0)
		)
	END)`

func queryStatsRows(ctx context.Context, tx *sql.Tx, f *preparedStatsFilter) (*sql.Rows, error) {
	query := `SELECT unix_milli, request_id, api_type, payload_json FROM request_logs WHERE unix_milli >= ? AND unix_milli <= ?`
	args := make([]any, 0, 3)
	args = append(args, f.from, f.to)
	if f.apiType != "" {
		query += ` AND api_type = ?`
		args = append(args, f.apiType)
	}
	return tx.QueryContext(ctx, query, args...)
}

type statsRow struct {
	unixMilli int64
	requestID string
	apiType   string
	parsed    parsedRequestStatRow
	channel   string
	model     string
	status    string
	errLabel  string
	upstream  string
	keyMask   string
}

func scanStatRow(row sqlitedb.Scanner) (statsRow, error) {
	var (
		r       statsRow
		payload string
	)
	if err := row.Scan(&r.unixMilli, &r.requestID, &r.apiType, &payload); err != nil {
		return statsRow{}, err
	}
	r.parsed = parseRequestStatPayload(payload)
	r.channel = r.parsed.channelLabel()
	r.model = r.parsed.modelLabel(r.apiType)
	r.status = r.parsed.statusLabel()
	r.errLabel = r.parsed.errorLabel()
	r.upstream = r.parsed.upstreamLabel()
	r.keyMask = r.parsed.keyMaskLabel()
	return r, nil
}

func scanSummaryOnly(ctx context.Context, tx *sql.Tx, filter RequestStatsFilter) (RequestStatsSummary, error) {
	pf := prepareStatsFilter(filter)
	rows, err := queryStatsRows(ctx, tx, &pf)
	if err != nil {
		return RequestStatsSummary{}, fmt.Errorf("汇总请求统计失败: %w", err)
	}
	acc := newSummaryAccumulator(pf.from, pf.to)
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		r, err := scanStatRow(row)
		if err != nil {
			return err
		}
		if !pf.matches(r.requestID, &r.parsed, r.channel, r.model, r.status, r.errLabel, r.upstream, r.keyMask) {
			return nil
		}
		acc.add(r.requestID, &r.parsed, r.parsed.normalizedInput())
		return nil
	})
	if err != nil {
		return RequestStatsSummary{}, fmt.Errorf("汇总请求统计失败: %w", err)
	}
	return acc.finalize(), nil
}

func (s *Store) QueryRequestStats(ctx context.Context, filter RequestStatsFilter, interval time.Duration, previous *RequestStatsFilter) (RequestStatsResult, error) {
	result := RequestStatsResult{
		From: time.UnixMilli(filter.From), To: time.UnixMilli(filter.To), Interval: interval.String(),
		DataPoints: []RequestStatsPoint{}, Channels: []RequestStatsDimension{}, Models: []RequestStatsDimension{}, Errors: []RequestStatsDimension{},
		Protocols: []RequestStatsDimension{}, Statuses: []RequestStatsDimension{}, Upstreams: []RequestStatsDimension{}, Keys: []RequestStatsDimension{},
		Facets: RequestStatsFacets{Channels: []string{}, Models: []string{}},
	}
	if s == nil || s.readDB == nil {
		return result, fmt.Errorf("请求日志存储未初始化")
	}
	if filter.From <= 0 || filter.To < filter.From || interval < time.Minute {
		return result, fmt.Errorf("统计时间范围或聚合粒度无效")
	}
	intervalMs := interval.Milliseconds()
	bucketCount := int((filter.To-filter.From)/intervalMs + 1)
	if bucketCount > 200 {
		return result, fmt.Errorf("统计数据点超过 200 个，请增大聚合粒度")
	}
	result.RetentionDays = s.storagePolicy().CallDays

	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, fmt.Errorf("开启请求统计只读事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")

	pf := prepareStatsFilter(filter)
	rows, err := queryStatsRows(ctx, tx, &pf)
	if err != nil {
		return result, fmt.Errorf("查询请求统计失败: %w", err)
	}

	summaryAcc := newSummaryAccumulator(pf.from, pf.to)
	pointAccs := make([]pointAccumulator, bucketCount)
	dimChannels := make(map[string]*dimAccumulator)
	dimModels := make(map[string]*dimAccumulator)
	dimErrors := make(map[string]*dimAccumulator)
	dimProtocols := make(map[string]*dimAccumulator)
	dimStatuses := make(map[string]*dimAccumulator)
	dimUpstreams := make(map[string]*dimAccumulator)
	dimKeys := make(map[string]*dimAccumulator)
	facetChannels := make(map[string]struct{})
	facetModels := make(map[string]struct{})

	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		r, err := scanStatRow(row)
		if err != nil {
			return err
		}
		// 候选项只受时间和协议限制，当前选中的渠道或模型不能把其他选项隐藏。
		if strings.TrimSpace(r.channel) != "" {
			facetChannels[r.channel] = struct{}{}
		}
		if strings.TrimSpace(r.model) != "" {
			facetModels[r.model] = struct{}{}
		}
		if !pf.matches(r.requestID, &r.parsed, r.channel, r.model, r.status, r.errLabel, r.upstream, r.keyMask) {
			return nil
		}

		normInput := r.parsed.normalizedInput()
		summaryAcc.add(r.requestID, &r.parsed, normInput)

		if idx := int((r.unixMilli - pf.from) / intervalMs); idx >= 0 && idx < len(pointAccs) {
			pointAccs[idx].add(&r.parsed, normInput)
		}

		addDimension(dimChannels, r.channel, &r.parsed, normInput)
		addDimension(dimModels, r.model, &r.parsed, normInput)
		if r.parsed.isError() {
			addDimension(dimErrors, r.errLabel, &r.parsed, normInput)
		}
		if r.apiType != "" {
			addDimension(dimProtocols, r.apiType, &r.parsed, normInput)
		}
		addDimension(dimStatuses, r.status, &r.parsed, normInput)
		addDimension(dimUpstreams, r.upstream, &r.parsed, normInput)
		addDimension(dimKeys, r.keyMask, &r.parsed, normInput)
		return nil
	})
	if err != nil {
		return result, fmt.Errorf("聚合请求统计失败: %w", err)
	}

	result.Summary = summaryAcc.finalize()
	result.DataPoints = finalizeStatsPoints(pointAccs, pf.from, intervalMs)
	result.Channels = finalizeDimensions(dimChannels, pf.dimSort)
	result.Models = finalizeDimensions(dimModels, pf.dimSort)
	result.Errors = finalizeDimensions(dimErrors, pf.dimSort)
	result.Protocols = finalizeDimensions(dimProtocols, pf.dimSort)
	result.Statuses = finalizeDimensions(dimStatuses, pf.dimSort)
	result.Upstreams = finalizeDimensions(dimUpstreams, pf.dimSort)
	result.Keys = finalizeDimensions(dimKeys, pf.dimSort)

	result.Facets.Channels = sortedFacetKeys(facetChannels)
	result.Facets.Models = sortedFacetKeys(facetModels)

	if previous != nil {
		value, err := scanSummaryOnly(ctx, tx, *previous)
		if err != nil {
			return result, err
		}
		result.PreviousSummary = &value
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

func sortedFacetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	return slices.Sorted(maps.Keys(set))
}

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

type parsedRequestStatRow struct {
	success             bool
	retried             bool
	stream              bool
	hasInputTotal       bool
	inputTotalTokens    int64
	inputTokens         int64
	outputTokens        int64
	cacheCreationTokens int64
	cacheReadTokens     int64
	durationMs          float64
	firstTokenMs        float64
	tps                 float64
	channelName         string
	channelIndexRaw     string
	hasChannelIndex     bool
	model               string
	resolvedModel       string
	sentUpstreamModel   string
	responseModel       string
	status              string
	errorType           string
	errorMessage        string
	baseURL             string
	keyMask             string
	attemptID           string
	conversationID      string
}

func parseRequestStatPayload(payload string) parsedRequestStatRow {
	var r parsedRequestStatRow
	gjson.Parse(payload).ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "success":
			r.success = value.Bool()
		case "retried":
			r.retried = value.Bool()
		case "stream":
			r.stream = value.Bool()
		case "inputTotalTokens":
			if value.Type != gjson.Null {
				r.hasInputTotal = true
				r.inputTotalTokens = value.Int()
			}
		case "inputTokens":
			r.inputTokens = value.Int()
		case "outputTokens":
			r.outputTokens = value.Int()
		case "cacheCreationTokens":
			r.cacheCreationTokens = value.Int()
		case "cacheReadTokens":
			r.cacheReadTokens = value.Int()
		case "durationMs":
			r.durationMs = value.Float()
		case "firstTokenMs":
			r.firstTokenMs = value.Float()
		case "tps":
			r.tps = value.Float()
		case "channelName":
			if value.Type == gjson.String {
				r.channelName = value.Str
			}
		case "channelIndex":
			if value.Type != gjson.Null {
				r.hasChannelIndex = true
				r.channelIndexRaw = value.String()
			}
		case "model":
			if value.Type == gjson.String {
				r.model = value.Str
			}
		case "resolvedModel":
			if value.Type == gjson.String {
				r.resolvedModel = value.Str
			}
		case "sentUpstreamModel":
			if value.Type == gjson.String {
				r.sentUpstreamModel = value.Str
			}
		case "upstreamResponseModel":
			if value.Type == gjson.String {
				r.responseModel = value.Str
			}
		case "status":
			if value.Type == gjson.String {
				r.status = value.Str
			}
		case "errorType":
			if value.Type == gjson.String {
				r.errorType = value.Str
			}
		case "errorMessage":
			if value.Type == gjson.String {
				r.errorMessage = value.Str
			}
		case "baseUrl":
			if value.Type == gjson.String {
				r.baseURL = value.Str
			}
		case "keyMask":
			if value.Type == gjson.String {
				r.keyMask = value.Str
			}
		case "attemptId":
			if value.Type == gjson.String {
				r.attemptID = value.Str
			}
		case "conversationId":
			if value.Type == gjson.String {
				r.conversationID = value.Str
			}
		}
		return true
	})
	return r
}

func (r *parsedRequestStatRow) normalizedInput() int64 {
	if r.hasInputTotal {
		return r.inputTotalTokens
	}
	if r.cacheReadTokens > r.inputTokens {
		return r.inputTokens + r.cacheReadTokens + r.cacheCreationTokens
	}
	return max(r.inputTokens, r.cacheReadTokens+r.cacheCreationTokens)
}

func (r *parsedRequestStatRow) channelLabel() string {
	if r.channelName != "" {
		return r.channelName
	}
	if r.hasChannelIndex {
		return "#" + r.channelIndexRaw
	}
	return "#?"
}

func (r *parsedRequestStatRow) modelLabel(apiType string) string {
	// 搜索请求没有模型维度，用搜索渠道名归属，避免落进“未知模型”。
	if r.resolvedModel == "" && r.model == "" && apiType == "search" && r.channelName != "" {
		return r.channelName
	}
	if r.resolvedModel != "" {
		return r.resolvedModel
	}
	if r.model != "" {
		return r.model
	}
	return "未知模型"
}

func (r *parsedRequestStatRow) statusLabel() string {
	switch r.status {
	case "success":
		return "completed"
	case "error":
		return "failed"
	case "":
		return "unknown"
	default:
		return r.status
	}
}

func (r *parsedRequestStatRow) isError() bool {
	return !r.success || r.errorMessage != ""
}

func (r *parsedRequestStatRow) errorLabel() string {
	if r.errorType != "" {
		return r.errorType
	}
	return "unknown_error"
}

func (r *parsedRequestStatRow) upstreamLabel() string {
	if r.baseURL != "" {
		return r.baseURL
	}
	return "未记录"
}

func (r *parsedRequestStatRow) keyMaskLabel() string {
	if r.keyMask != "" {
		return r.keyMask
	}
	return "未记录"
}

type preparedStatsFilter struct {
	from        int64
	to          int64
	apiType     string
	channel     string
	model       string
	status      string
	errorType   string
	upstream    string
	keyMask     string
	searchLower string
	dimSort     string
}

func prepareStatsFilter(filter RequestStatsFilter) preparedStatsFilter {
	return preparedStatsFilter{
		from:        filter.From,
		to:          filter.To,
		apiType:     strings.ToLower(strings.TrimSpace(filter.APIType)),
		channel:     strings.TrimSpace(filter.Channel),
		model:       strings.TrimSpace(filter.Model),
		status:      strings.TrimSpace(filter.Status),
		errorType:   strings.TrimSpace(filter.ErrorType),
		upstream:    strings.TrimSpace(filter.Upstream),
		keyMask:     strings.TrimSpace(filter.KeyMask),
		searchLower: strings.ToLower(strings.TrimSpace(filter.Search)),
		dimSort:     filter.DimensionSort,
	}
}

func (f *preparedStatsFilter) matches(requestID string, r *parsedRequestStatRow, ch, model, status, errLabel, upstream, keyMask string) bool {
	if f.channel != "" && ch != f.channel {
		return false
	}
	if f.model != "" && model != f.model {
		return false
	}
	if f.status != "" && status != f.status {
		return false
	}
	if f.errorType != "" && (!r.isError() || errLabel != f.errorType) {
		return false
	}
	if f.upstream != "" && upstream != f.upstream {
		return false
	}
	if f.keyMask != "" && keyMask != f.keyMask {
		return false
	}
	if f.searchLower != "" {
		haystack := strings.ToLower(
			requestID + " " + r.attemptID + " " + r.conversationID + " " +
				r.channelName + " " + r.model + " " + r.resolvedModel + " " +
				r.sentUpstreamModel + " " + r.responseModel + " " + r.errorMessage,
		)
		if !strings.Contains(haystack, f.searchLower) {
			return false
		}
	}
	return true
}
