package logger

import (
	"context"
	"fmt"
	"strings"
	"time"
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
	// cacheInputTokens 是逐条归一后的输入总量，只供计算 CacheHitRate。
	cacheInputTokens  int64
	AvgDurationMs     float64 `json:"avgDurationMs"`
	P50DurationMs     float64 `json:"p50DurationMs"`
	P95DurationMs     float64 `json:"p95DurationMs"`
	MaxDurationMs     float64 `json:"maxDurationMs"`
	AvgFirstTokenMs   float64 `json:"avgFirstTokenMs"`
	P50FirstTokenMs   float64 `json:"p50FirstTokenMs"`
	P95FirstTokenMs   float64 `json:"p95FirstTokenMs"`
	AvgTPS            float64 `json:"avgTps"`
	DurationSamples   int64   `json:"durationSamples"`
	FirstTokenSamples int64   `json:"firstTokenSamples"`
	Duration          string  `json:"duration"`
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
const normalizedInputSQL = `CASE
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
	END`

const requestSummarySelect = `SELECT
	COUNT(*),
	COUNT(DISTINCT NULLIF(request_id, '')),
	COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.success'), 0) = 1 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.success'), 0) != 1 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.retried'), 0) = 1 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0)), 0),
	COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.outputTokens') AS INTEGER), 0)), 0),
	COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.cacheCreationTokens') AS INTEGER), 0)), 0),
	COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.cacheReadTokens') AS INTEGER), 0)), 0),
	COALESCE(SUM(` + normalizedInputSQL + `), 0),
	COALESCE(AVG(CASE WHEN COALESCE(json_extract(payload_json, '$.durationMs'), 0) > 0 THEN json_extract(payload_json, '$.durationMs') END), 0),
	COALESCE(MAX(COALESCE(json_extract(payload_json, '$.durationMs'), 0)), 0),
	COALESCE(AVG(CASE WHEN COALESCE(json_extract(payload_json, '$.firstTokenMs'), 0) > 0 THEN json_extract(payload_json, '$.firstTokenMs') END), 0),
	COALESCE(AVG(CASE
		WHEN COALESCE(json_extract(payload_json, '$.tps'), 0) > 0
			AND COALESCE(json_extract(payload_json, '$.tps'), 0) <= 2000
			AND (
				COALESCE(json_extract(payload_json, '$.stream'), 0) != 1
				OR COALESCE(json_extract(payload_json, '$.firstTokenMs'), 0) <= 0
				OR (COALESCE(json_extract(payload_json, '$.durationMs'), 0) - COALESCE(json_extract(payload_json, '$.firstTokenMs'), 0)) >= 200
			)
		THEN json_extract(payload_json, '$.tps')
	END), 0),
	COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.durationMs'), 0) > 0 THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.firstTokenMs'), 0) > 0 THEN 1 ELSE 0 END), 0)
	FROM request_logs`

type requestStatsQuery struct {
	RequestStatsFilter
	where string
	args  []any
}

func (filter RequestStatsFilter) query() requestStatsQuery {
	where, args := requestLogWhere(RequestLogPageOptions{
		From: filter.From, To: filter.To, APIType: filter.APIType, Search: filter.Search,
		Channel: filter.Channel, Model: filter.Model, Status: filter.Status, ErrorType: filter.ErrorType,
		Upstream: filter.Upstream, KeyMask: filter.KeyMask,
	})
	return requestStatsQuery{RequestStatsFilter: filter, where: where, args: args}
}

func (s *Store) queryRequestStatsSummary(ctx context.Context, filter requestStatsQuery) (RequestStatsSummary, error) {
	summary := RequestStatsSummary{Duration: (time.Duration(max(filter.To-filter.From, 0)) * time.Millisecond).String()}
	err := s.readDB.QueryRowContext(ctx, requestSummarySelect+filter.where, filter.args...).Scan(
		&summary.TotalRequests, &summary.TotalCalls, &summary.TotalSuccess, &summary.TotalFailure,
		&summary.TotalRetried, &summary.TotalInputTokens, &summary.TotalOutputTokens,
		&summary.TotalCacheCreationTokens, &summary.TotalCacheReadTokens, &summary.cacheInputTokens,
		&summary.AvgDurationMs, &summary.MaxDurationMs, &summary.AvgFirstTokenMs,
		&summary.AvgTPS, &summary.DurationSamples, &summary.FirstTokenSamples,
	)
	if err != nil {
		return summary, fmt.Errorf("汇总请求统计失败: %w", err)
	}
	if summary.TotalRequests > 0 {
		summary.AvgSuccessRate = float64(summary.TotalSuccess) / float64(summary.TotalRequests) * 100
		summary.RetryRate = float64(summary.TotalRetried) / float64(summary.TotalRequests) * 100
	}
	if summary.cacheInputTokens > 0 {
		summary.CacheHitRate = float64(summary.TotalCacheReadTokens) / float64(summary.cacheInputTokens) * 100
	}
	if summary.DurationSamples > 0 {
		if summary.P50DurationMs, summary.P95DurationMs, err = queryRequestLogPercentiles(ctx, s.readDB, filter.where, filter.args, "durationMs"); err != nil {
			return summary, fmt.Errorf("计算耗时分位数失败: %w", err)
		}
	}
	if summary.FirstTokenSamples > 0 {
		if summary.P50FirstTokenMs, summary.P95FirstTokenMs, err = queryRequestLogPercentiles(ctx, s.readDB, filter.where, filter.args, "firstTokenMs"); err != nil {
			return summary, fmt.Errorf("计算首字分位数失败: %w", err)
		}
	}
	return summary, nil
}

func (s *Store) queryRequestStatsPoints(ctx context.Context, filter requestStatsQuery, interval time.Duration) ([]RequestStatsPoint, error) {
	intervalMs := interval.Milliseconds()
	bucketExpr := `(((unix_milli - ?) / ?) * ? + ?)`
	bucketArgs := []any{filter.From, intervalMs, intervalMs, filter.From}
	query := `SELECT ` + bucketExpr + ` AS bucket,
		COUNT(*),
		COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.success'), 0) = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0)), 0),
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.outputTokens') AS INTEGER), 0)), 0),
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.cacheCreationTokens') AS INTEGER), 0)), 0),
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.cacheReadTokens') AS INTEGER), 0)), 0),
		COALESCE(SUM(` + normalizedInputSQL + `), 0),
		COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.retried'), 0) = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(AVG(CASE WHEN COALESCE(json_extract(payload_json, '$.durationMs'), 0) > 0 THEN json_extract(payload_json, '$.durationMs') END), 0),
		COALESCE(AVG(CASE WHEN COALESCE(json_extract(payload_json, '$.firstTokenMs'), 0) > 0 THEN json_extract(payload_json, '$.firstTokenMs') END), 0)
		FROM request_logs` + filter.where + ` GROUP BY bucket ORDER BY bucket`
	queryArgs := append(bucketArgs, filter.args...)
	rows, err := s.readDB.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("查询请求趋势失败: %w", err)
	}
	defer rows.Close()
	points := make([]RequestStatsPoint, (filter.To-filter.From)/intervalMs+1)
	for rows.Next() {
		var bucket int64
		var point RequestStatsPoint
		var cacheInputTokens int64
		if err := rows.Scan(&bucket, &point.RequestCount, &point.SuccessCount, &point.InputTokens, &point.OutputTokens,
			&point.CacheCreationTokens, &point.CacheReadTokens, &cacheInputTokens, &point.RetriedCount,
			&point.AvgDurationMs, &point.AvgFirstTokenMs); err != nil {
			return nil, err
		}
		point.FailureCount = point.RequestCount - point.SuccessCount
		point.SuccessRate = float64(point.SuccessCount) / float64(point.RequestCount) * 100
		if cacheInputTokens > 0 {
			point.CacheHitRate = float64(point.CacheReadTokens) / float64(cacheInputTokens) * 100
		}
		points[(bucket-filter.From)/intervalMs] = point
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range points {
		points[i].Timestamp = time.UnixMilli(filter.From + int64(i)*intervalMs)
	}
	return points, nil
}

func (s *Store) queryRequestStatsDimensions(ctx context.Context, filter requestStatsQuery, expression, extraWhere string) ([]RequestStatsDimension, error) {
	where := filter.where + extraWhere
	orderBy := "COUNT(*) DESC"
	switch filter.DimensionSort {
	case "failures":
		orderBy = "(COUNT(*) - successes) DESC, COUNT(*) DESC"
	case "failureRate":
		orderBy = "(1.0 - 1.0 * successes / COUNT(*)) DESC, COUNT(*) DESC"
	case "tokens":
		orderBy = "(input_tokens + output_tokens) DESC"
	case "duration":
		orderBy = "avg_duration DESC"
	}

	query := `SELECT ` + expression + ` AS name, COUNT(*),
		COALESCE(SUM(CASE WHEN COALESCE(json_extract(payload_json, '$.success'), 0) = 1 THEN 1 ELSE 0 END), 0) AS successes,
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.inputTokens') AS INTEGER), 0)), 0) AS input_tokens,
		COALESCE(SUM(COALESCE(CAST(json_extract(payload_json, '$.outputTokens') AS INTEGER), 0)), 0) AS output_tokens,
		COALESCE(AVG(CASE WHEN COALESCE(json_extract(payload_json, '$.durationMs'), 0) > 0 THEN json_extract(payload_json, '$.durationMs') END), 0) AS avg_duration
		FROM request_logs` + where + ` GROUP BY name ORDER BY ` + orderBy + `, name`
	rows, err := s.readDB.QueryContext(ctx, query, filter.args...)
	if err != nil {
		return nil, fmt.Errorf("查询统计维度失败: %w", err)
	}
	defer rows.Close()
	items := make([]RequestStatsDimension, 0)
	for rows.Next() {
		var item RequestStatsDimension
		if err := rows.Scan(&item.Name, &item.RequestCount, &item.SuccessCount, &item.InputTokens, &item.OutputTokens, &item.AvgDurationMs); err != nil {
			return nil, err
		}
		item.FailureCount = item.RequestCount - item.SuccessCount
		item.TotalTokens = item.InputTokens + item.OutputTokens
		if item.RequestCount > 0 {
			item.SuccessRate = float64(item.SuccessCount) / float64(item.RequestCount) * 100
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) queryRequestStatsFacets(ctx context.Context, filter RequestStatsFilter) (RequestStatsFacets, error) {
	facets := RequestStatsFacets{Channels: []string{}, Models: []string{}}
	// 候选项只受时间和协议限制，当前选中的渠道或模型不能把其他选项隐藏。
	where, args := requestLogWhere(RequestLogPageOptions{From: filter.From, To: filter.To, APIType: filter.APIType})
	for _, item := range []struct {
		expression string
		target     *[]string
	}{{requestChannelExpr, &facets.Channels}, {requestModelExpr, &facets.Models}} {
		rows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT `+item.expression+` AS name FROM request_logs`+where+` ORDER BY name`, args...)
		if err != nil {
			return facets, fmt.Errorf("读取统计筛选项失败: %w", err)
		}
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				rows.Close()
				return facets, err
			}
			if strings.TrimSpace(value) != "" {
				*item.target = append(*item.target, value)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return facets, err
		}
		rows.Close()
	}
	return facets, nil
}

func (s *Store) QueryRequestStats(ctx context.Context, filter RequestStatsFilter, interval time.Duration, previous *RequestStatsFilter) (RequestStatsResult, error) {
	result := RequestStatsResult{
		From: time.UnixMilli(filter.From), To: time.UnixMilli(filter.To), Interval: interval.String(),
		DataPoints: []RequestStatsPoint{}, Channels: []RequestStatsDimension{}, Models: []RequestStatsDimension{}, Errors: []RequestStatsDimension{},
		Facets: RequestStatsFacets{Channels: []string{}, Models: []string{}},
	}
	if s == nil || s.readDB == nil {
		return result, fmt.Errorf("请求日志存储未初始化")
	}
	if filter.From <= 0 || filter.To < filter.From || interval < time.Minute {
		return result, fmt.Errorf("统计时间范围或聚合粒度无效")
	}
	if count := (filter.To-filter.From)/interval.Milliseconds() + 1; count > 200 {
		return result, fmt.Errorf("统计数据点超过 200 个，请增大聚合粒度")
	}
	result.RetentionDays = s.storagePolicy().CallDays
	query := filter.query()
	var err error
	if result.Summary, err = s.queryRequestStatsSummary(ctx, query); err != nil {
		return result, err
	}
	if result.DataPoints, err = s.queryRequestStatsPoints(ctx, query, interval); err != nil {
		return result, err
	}
	for _, dimension := range []struct {
		items      *[]RequestStatsDimension
		expression string
		predicate  string
	}{
		{&result.Channels, requestChannelExpr, ""},
		{&result.Models, requestModelExpr, ""},
		{&result.Errors, requestErrorExpr, requestErrorWhere},
		{&result.Protocols, "api_type", ` AND api_type <> ''`},
		{&result.Statuses, requestStatusExpr, ""},
		{&result.Upstreams, requestUpstreamExpr, ""},
		{&result.Keys, requestKeyMaskExpr, ""},
	} {
		if *dimension.items, err = s.queryRequestStatsDimensions(ctx, query, dimension.expression, dimension.predicate); err != nil {
			return result, err
		}
	}
	if result.Facets, err = s.queryRequestStatsFacets(ctx, filter); err != nil {
		return result, err
	}
	if previous != nil {
		value, err := s.queryRequestStatsSummary(ctx, previous.query())
		if err != nil {
			return result, err
		}
		result.PreviousSummary = &value
	}
	return result, nil
}
