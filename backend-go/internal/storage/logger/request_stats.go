package logger

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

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
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
