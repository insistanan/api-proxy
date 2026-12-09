package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	defaultSystemLogLimit = 100
	maxSystemLogLimit     = 200
	maxDetailTrafficRows  = 256
	maxDetailTrafficBytes = 4 << 20
	maxDetailRequestRows  = 100
	maxDetailRequestBytes = 1 << 20
	detailQueryTimeout    = 5 * time.Second
)

var ErrLogDetailTooLarge = errors.New("请求详情超过查询上限，请使用 CLI 按时间范围查询")

var requiredSystemLogPhases = []string{
	PhaseClientRequest,
	PhaseUpstreamRequest,
	PhaseUpstreamResponse,
}

type trafficRowMeta struct {
	ID         int64
	RequestID  string
	UnixMilli  int64
	Timestamp  string
	Phase      string
	APIType    string
	StatusCode int
	Stream     bool
	Truncated  bool
	Lifecycle  *RequestLifecycle
}

type requestLogMeta struct {
	LogID          int64  `json:"-"`
	UnixMilli      int64  `json:"-"`
	FirstAt        int64  `json:"-"`
	Timestamp      string `json:"-"`
	APIType        string `json:"-"`
	Stream         bool   `json:"stream"`
	ChannelName    string `json:"channelName"`
	Model          string `json:"model"`
	ResolvedModel  string `json:"resolvedModel"`
	Status         string `json:"status"`
	ConversationID string `json:"conversationId"`
	StatusCode     int    `json:"statusCode"`
	ErrorType      string `json:"errorType"`
	ErrorMessage   string `json:"errorMessage"`
	Retried        bool   `json:"retried"`
}

// ListSystemLogSummaries 优先读取请求摘要索引；旧库按 request_id 聚合流量记录，列表不带正文。
func (s *Store) ListSystemLogSummaries(ctx context.Context, opts SystemLogListOptions) ([]SystemLogSummary, error) {
	if s == nil {
		return nil, nil
	}
	if s.requestIndex {
		return s.listIndexedSummaries(ctx, opts)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSystemLogLimit
	}
	if limit > maxSystemLogLimit {
		limit = maxSystemLogLimit
	}
	apiType := strings.ToLower(strings.TrimSpace(opts.APIType))

	query := `SELECT request_id, MAX(unix_milli) AS last_unix, MAX(id) AS last_id
		FROM traffic_logs
		WHERE request_id != ''`
	args := make([]any, 0, 2)
	if apiType != "" {
		query += ` AND LOWER(api_type) = ?`
		args = append(args, apiType)
	}
	query += ` GROUP BY request_id ORDER BY last_unix DESC, last_id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志列表失败: %w", err)
	}
	defer rows.Close()

	requestIDs := make([]string, 0, limit)
	for rows.Next() {
		var requestID string
		var lastUnix, lastID int64
		if err := rows.Scan(&requestID, &lastUnix, &lastID); err != nil {
			return nil, err
		}
		requestIDs = append(requestIDs, requestID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(requestIDs) == 0 {
		return []SystemLogSummary{}, nil
	}

	metasByRequest, err := s.loadTrafficRowMeta(ctx, requestIDs)
	if err != nil {
		return nil, err
	}
	requestMetaByID, err := s.loadRequestLogMeta(ctx, requestIDs)
	if err != nil {
		return nil, err
	}

	summaries := make([]SystemLogSummary, 0, len(requestIDs))
	for _, requestID := range requestIDs {
		summary := buildSystemLogSummary(requestID, metasByRequest[requestID], requestMetaByID[requestID])
		s.adjustLifecycleStatus(&summary, metasByRequest[requestID])
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

// QueryTrafficByRequestID 返回某次请求的全部流量行（含正文），按写入顺序。
func (s *Store) QueryTrafficByRequestID(ctx context.Context, requestID string) ([]TrafficLog, error) {
	return s.queryTrafficByRequestID(ctx, requestID, false)
}

func (s *Store) queryTrafficByRequestID(ctx context.Context, requestID string, bounded bool) ([]TrafficLog, error) {
	if s == nil {
		return nil, nil
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, fmt.Errorf("requestId 不能为空")
	}
	query := s.trafficSelect() + ` WHERE t.request_id = ? ORDER BY t.unix_milli ASC, t.id ASC`
	if bounded {
		query += fmt.Sprintf(" LIMIT %d", maxDetailTrafficRows+1)
	}
	rows, err := s.readDB.QueryContext(ctx, query, requestID)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志详情失败: %w", err)
	}
	defer rows.Close()

	entries := make([]TrafficLog, 0)
	bytes := 0
	for rows.Next() {
		entry, err := s.scanTrafficRow(rows)
		if err != nil {
			return nil, err
		}
		bytes += len(entry.Body) + len(entry.HeadersJSON) + len(entry.URL) + 512
		if bounded && (len(entries) >= maxDetailTrafficRows || bytes > maxDetailTrafficBytes) {
			return nil, ErrLogDetailTooLarge
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// GetSystemLogDetail 返回一次请求的完整详情；超出 Web 预算时明确报错，避免半份正文参与比较。
func (s *Store) GetSystemLogDetail(ctx context.Context, requestID string) (*SystemLogDetail, error) {
	if s == nil {
		return nil, nil
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, fmt.Errorf("requestId 不能为空")
	}
	ctx, cancel := context.WithTimeout(ctx, detailQueryTimeout)
	defer cancel()
	trafficLogs, err := s.queryTrafficByRequestID(ctx, requestID, true)
	if err != nil {
		return nil, err
	}
	requestLogs, err := s.queryRequestLogs(ctx, QueryOptions{RequestID: requestID, Ascending: true, Limit: maxDetailRequestRows + 1}, maxDetailRequestBytes)
	if err != nil {
		return nil, err
	}
	if len(requestLogs) > maxDetailRequestRows {
		return nil, ErrLogDetailTooLarge
	}
	if len(trafficLogs) == 0 && len(requestLogs) == 0 {
		return nil, nil
	}
	metas := make([]trafficRowMeta, 0, len(trafficLogs))
	for _, entry := range trafficLogs {
		lifecycle, err := parseTrafficLifecycle(entry.Phase, entry.Body)
		if err != nil {
			return nil, err
		}
		metas = append(metas, trafficRowMeta{
			RequestID:  entry.RequestID,
			ID:         entry.ID,
			UnixMilli:  entry.UnixMilli,
			Timestamp:  entry.Timestamp,
			Phase:      entry.Phase,
			APIType:    entry.APIType,
			StatusCode: entry.StatusCode,
			Stream:     entry.Stream,
			Truncated:  entry.Truncated,
			Lifecycle:  lifecycle,
		})
	}
	requestMetas, err := s.loadRequestLogMeta(ctx, []string{requestID})
	if err != nil {
		return nil, err
	}
	summary := buildSystemLogSummary(requestID, metas, requestMetas[requestID])
	s.adjustLifecycleStatus(&summary, metas)
	contexts := make([]*ContextSnapshot, 0, 3)
	input := inputContext(trafficLogs)
	if input != nil {
		contexts = append(contexts, input)
	}
	for _, entry := range trafficLogs {
		if entry.Phase == PhaseUpstreamRequest {
			snapshot := AnalyzeContext(entry)
			snapshot.InputChange = CompareContexts(requestID, input, snapshot)
			contexts = append(contexts, snapshot)
		}
	}
	change, err := s.contextChange(ctx, summary, input)
	if err != nil {
		return nil, err
	}
	links, err := s.toolLinks(ctx, summary)
	if err != nil {
		return nil, err
	}
	return &SystemLogDetail{
		RequestID:     requestID,
		Summary:       summary,
		TrafficLogs:   trafficLogs,
		RequestLogs:   requestLogs,
		Contexts:      contexts,
		ContextChange: change,
		ToolLinks:     links,
	}, nil
}

func (s *Store) loadTrafficRowMeta(ctx context.Context, requestIDs []string) (map[string][]trafficRowMeta, error) {
	return loadTrafficRowMetaFrom(ctx, s.readDB, requestIDs)
}

type logQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadTrafficRowMetaFrom(ctx context.Context, db logQuerier, requestIDs []string) (map[string][]trafficRowMeta, error) {
	placeholders, args := sqlInPlaceholders(requestIDs)
	query := `SELECT id, request_id, unix_milli, timestamp, phase, api_type, status_code, stream, truncated,
		CASE WHEN phase IN ('request_start', 'request_end') THEN body ELSE '' END
		FROM traffic_logs WHERE request_id IN (` + placeholders + `)
		ORDER BY unix_milli ASC, id ASC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志摘要失败: %w", err)
	}
	defer rows.Close()

	result := make(map[string][]trafficRowMeta, len(requestIDs))
	for rows.Next() {
		var row trafficRowMeta
		var streamValue, truncatedValue int
		var lifecycleBody string
		if err := rows.Scan(
			&row.ID, &row.RequestID, &row.UnixMilli, &row.Timestamp, &row.Phase, &row.APIType,
			&row.StatusCode, &streamValue, &truncatedValue, &lifecycleBody,
		); err != nil {
			return nil, err
		}
		row.Stream = streamValue != 0
		row.Truncated = truncatedValue != 0
		row.Lifecycle, err = parseTrafficLifecycle(row.Phase, lifecycleBody)
		if err != nil {
			return nil, err
		}
		result[row.RequestID] = append(result[row.RequestID], row)
	}
	return result, rows.Err()
}

func (s *Store) loadRequestLogMeta(ctx context.Context, requestIDs []string) (map[string]*requestLogMeta, error) {
	return loadRequestLogMetaFrom(ctx, s.readDB, requestIDs)
}

func loadRequestLogMetaFrom(ctx context.Context, db logQuerier, requestIDs []string) (map[string]*requestLogMeta, error) {
	placeholders, args := sqlInPlaceholders(requestIDs)
	// 旧尝试只参与最早时间统计；通过现有 request_id/time/id 索引取最新一条正文。
	// 不把故障转移的整条尝试链读回 Go 后再丢弃。
	query := `WITH first_attempt AS (
		SELECT request_id, MIN(unix_milli) AS first_at FROM request_logs
		WHERE request_id IN (` + placeholders + `) GROUP BY request_id
	) SELECT r.id, r.request_id, r.unix_milli, r.timestamp, r.api_type, r.payload_json, f.first_at
		FROM first_attempt f JOIN request_logs r ON r.id = (
			SELECT latest.id FROM request_logs latest WHERE latest.request_id = f.request_id
			ORDER BY latest.unix_milli DESC, latest.id DESC LIMIT 1
		)`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志元数据失败: %w", err)
	}
	defer rows.Close()

	result := make(map[string]*requestLogMeta, len(requestIDs))
	for rows.Next() {
		var requestID string
		var payload []byte
		var id, stamp, firstAt int64
		var timestamp, apiType string
		if err := rows.Scan(&id, &requestID, &stamp, &timestamp, &apiType, &payload, &firstAt); err != nil {
			return nil, err
		}
		result[requestID], err = parseRequestLogMeta(json.RawMessage(payload))
		if err != nil {
			return nil, err
		}
		meta := result[requestID]
		meta.LogID, meta.UnixMilli, meta.FirstAt = id, stamp, firstAt
		meta.Timestamp, meta.APIType = timestamp, apiType
	}
	return result, rows.Err()
}

func parseRequestLogMeta(payload json.RawMessage) (*requestLogMeta, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("请求日志元数据不能为空")
	}
	var meta requestLogMeta
	if err := json.Unmarshal(payload, &meta); err != nil {
		return nil, fmt.Errorf("解析请求日志元数据失败: %w", err)
	}
	return &meta, nil
}

func buildSystemLogSummary(requestID string, rows []trafficRowMeta, meta *requestLogMeta) SystemLogSummary {
	summary := SystemLogSummary{
		RequestID: requestID,
		Phases:    make([]string, 0, 4),
	}
	seenPhase := make(map[string]struct{}, 4)
	var started, ended *RequestLifecycle
	for _, row := range rows {
		if row.Phase == PhaseRequestStart {
			started = row.Lifecycle
		}
		if row.Phase == PhaseRequestEnd {
			ended = row.Lifecycle
		}
		if _, exists := seenPhase[row.Phase]; !exists && row.Phase != "" {
			seenPhase[row.Phase] = struct{}{}
			summary.Phases = append(summary.Phases, row.Phase)
		}
		if row.UnixMilli >= summary.UnixMilli {
			summary.UnixMilli = row.UnixMilli
			summary.Timestamp = row.Timestamp
		}
		if summary.APIType == "" && row.Phase == PhaseClientRequest && row.APIType != "" {
			summary.APIType = row.APIType
		}
		if row.Phase == PhaseUpstreamResponse || row.Phase == PhaseUpstreamHeaders {
			summary.StatusCode = row.StatusCode
		}
		if row.Stream {
			summary.Stream = true
		}
		if row.Truncated {
			summary.Truncated = true
		}
	}
	if summary.APIType == "" {
		for _, row := range rows {
			if row.APIType != "" {
				summary.APIType = row.APIType
				break
			}
		}
	}
	for _, phase := range requiredSystemLogPhases {
		if _, exists := seenPhase[phase]; !exists {
			summary.MissingPhases = append(summary.MissingPhases, phase)
		}
	}
	if meta != nil {
		// 有流量记录时沿用旧索引口径；只有尝试指标的调用才补齐时间与入口。
		if len(rows) == 0 {
			summary.UnixMilli, summary.Timestamp = meta.UnixMilli, meta.Timestamp
			summary.APIType, summary.Stream, summary.StatusCode = meta.APIType, meta.Stream, meta.StatusCode
		}
		summary.ConversationID = meta.ConversationID
		summary.ErrorType = meta.ErrorType
		summary.ErrorMessage = meta.ErrorMessage
		summary.ChannelName = strings.TrimSpace(meta.ChannelName)
		summary.Status = strings.TrimSpace(meta.Status)
		summary.Model = strings.TrimSpace(meta.ResolvedModel)
		if summary.Model == "" {
			summary.Model = strings.TrimSpace(meta.Model)
		}
	}
	if started != nil {
		summary.CompactionKind, summary.CompactionEvidence = started.CompactionKind, started.CompactionEvidence
		summary.PromptPreview = started.PromptPreview
		summary.ClientFamily = started.ClientFamily
		summary.IdentitySource = started.IdentitySource
		summary.AgentID = started.AgentID
		summary.ParentAgentID = started.ParentAgentID
		summary.Context = started.Context
		if started.ConversationID != "" {
			summary.ConversationID = started.ConversationID
		}
		summary.RequestHash = started.RequestHash
		summary.Client = started.Client
		summary.StartedAt = started.StartedAt
		if summary.Model == "" {
			summary.Model = started.Model
		}
		summary.Status = "processing"
		if meta != nil && meta.Retried {
			summary.Status = "retrying"
		}
	}
	if ended != nil {
		summary.CompactionKind, summary.CompactionEvidence = ended.CompactionKind, ended.CompactionEvidence
		summary.PromptPreview = ended.PromptPreview
		summary.ClientFamily = ended.ClientFamily
		summary.IdentitySource = ended.IdentitySource
		if summary.AgentID == "" {
			summary.AgentID = ended.AgentID
		}
		if summary.ParentAgentID == "" {
			summary.ParentAgentID = ended.ParentAgentID
		}
		summary.Context = ended.Context
		if summary.ConversationID == "" {
			summary.ConversationID = ended.ConversationID
		}
		summary.RequestHash = ended.RequestHash
		summary.Client = ended.Client
		summary.StartedAt = ended.StartedAt
		summary.EndedAt = ended.EndedAt
		summary.DurationMs = ended.DurationMs
		summary.ClientStatusCode = ended.ClientStatusCode
		summary.Status = ended.Status
		summary.StatusCode = ended.StatusCode
		summary.ErrorType = ended.ErrorType
		summary.ErrorMessage = ended.ErrorMessage
		if summary.Model == "" {
			summary.Model = ended.Model
		}
	}
	summary.APIType = strings.ToLower(summary.APIType)
	if summary.StartedAt == 0 && len(rows) > 0 {
		summary.StartedAt = rows[0].UnixMilli
	}
	if summary.StartedAt == 0 && meta != nil {
		summary.StartedAt = meta.FirstAt
	}
	return summary
}

func parseTrafficLifecycle(phase, body string) (*RequestLifecycle, error) {
	if phase != PhaseRequestStart && phase != PhaseRequestEnd {
		return nil, nil
	}
	var state RequestLifecycle
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		return nil, fmt.Errorf("解析请求生命周期日志失败: %w", err)
	}
	return &state, nil
}

func (s *Store) adjustLifecycleStatus(summary *SystemLogSummary, rows []trafficRowMeta) {
	if summary.Status != "processing" && summary.Status != "retrying" {
		return
	}
	for _, row := range rows {
		if row.Phase == PhaseRequestStart && row.Lifecycle != nil && s.bootID != "" && row.Lifecycle.BootID != "" && row.Lifecycle.BootID != s.bootID {
			summary.Status = "interrupted"
			summary.ErrorType = "process_interrupted"
			summary.ErrorMessage = "上次进程退出前没有记录请求结束"
		}
	}
}

func sqlInPlaceholders(values []string) (string, []any) {
	placeholders := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, value := range values {
		placeholders = append(placeholders, "?")
		args = append(args, value)
	}
	return strings.Join(placeholders, ","), args
}

// dayTables 是手动清理与日期枚举要覆盖的全部日志表。
var dayTables = []string{"app_logs", "traffic_logs", "request_logs"}

// LocalDayRange 返回某个本地日历日 [00:00:00, 次日 00:00) 的 unix 毫秒区间。
// date 必须为 YYYY-MM-DD；非法格式直接报错，不做静默兜底。
func LocalDayRange(date string) (int64, int64, error) {
	trimmed := strings.TrimSpace(date)
	parsed, err := time.ParseInLocation("2006-01-02", trimmed, time.Local)
	if err != nil {
		return 0, 0, fmt.Errorf("无效的日期 %q（应为 YYYY-MM-DD）: %w", date, err)
	}
	start := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.Local)
	return start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli(), nil
}

// ListAvailableDates 汇总三张日志表的本地日历日与记录数，按日期倒序返回。
func (s *Store) ListAvailableDates(ctx context.Context) ([]AvailableDate, error) {
	if s == nil {
		return nil, nil
	}
	counts := make(map[string]*AvailableDate)
	for _, table := range dayTables {
		rows, err := s.readDB.QueryContext(ctx,
			`SELECT strftime('%Y-%m-%d', datetime(unix_milli / 1000, 'unixepoch', 'localtime')) AS day, COUNT(*) FROM `+table+` GROUP BY day`)
		if err != nil {
			return nil, fmt.Errorf("统计日志日期失败: %w", err)
		}
		for rows.Next() {
			var day sql.NullString
			var count int64
			if err := rows.Scan(&day, &count); err != nil {
				rows.Close()
				return nil, err
			}
			if !day.Valid || day.String == "" {
				continue
			}
			entry, exists := counts[day.String]
			if !exists {
				entry = &AvailableDate{Date: day.String}
				counts[day.String] = entry
			}
			entry.Count += count
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	dates := slices.Collect(maps.Values(counts))
	sort.Slice(dates, func(i, j int) bool { return dates[i].Date > dates[j].Date })
	result := make([]AvailableDate, 0, len(dates))
	for _, entry := range dates {
		result = append(result, *entry)
	}
	return result, nil
}

// logTables 是清理全部时需要重建的日志表；触发器和索引随表一起重建。
var logTables = []string{
	"app_logs", "traffic_logs", "request_logs",
	"traffic_bodies", "traffic_body_refs", "traffic_body_state",
	"log_tool_observations", "availability_samples",
	"log_request_index", "log_index_state",
}

// purgeDayBatch 是按天清理时每个事务删除的最大行数，避免长事务撑大 WAL。
const purgeDayBatch = 2000

// Purge 按全部或单个本地日历日删除日志。
// 全部清理直接重建日志表（等价 TRUNCATE），不再逐行删除并执行触发器；
// 按天清理分批提交；空间收缩统一交给后台任务，请求只等待删除完成。
func (s *Store) Purge(ctx context.Context, opts PurgeOptions) (PurgeResult, error) {
	var result PurgeResult
	if s == nil {
		return result, fmt.Errorf("日志存储不可用")
	}
	if s.readOnly {
		return result, fmt.Errorf("日志存储只读，无法清理")
	}
	if opts.All == (opts.Date != "") {
		return result, fmt.Errorf("清理范围必须且只能指定一项：all 或 date")
	}
	if err := s.FlushContext(ctx); err != nil {
		return result, fmt.Errorf("清理前排空日志队列失败: %w", err)
	}
	var err error
	if opts.All {
		result, err = s.resetLogTables(ctx)
	} else {
		result, err = s.purgeDay(ctx, opts.Date)
	}
	if err != nil {
		return result, err
	}
	s.statusMu.Lock()
	s.maintenance.DeletedRows += result.DeletedAppLogs + result.DeletedTrafficLogs + result.DeletedRequestLogs
	s.maintenance.LastCleanupAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.statusMu.Unlock()
	s.requestCompaction()
	return result, nil
}

// resetLogTables 丢弃并重建全部日志表：页释放是整表操作，不逐行触发删除逻辑，
// 也不会把整库改动写进 WAL。行数仅用于返回清理统计。
func (s *Store) resetLogTables(ctx context.Context) (PurgeResult, error) {
	var result PurgeResult
	counters := []struct {
		table string
		field *int64
	}{
		{"app_logs", &result.DeletedAppLogs},
		{"traffic_logs", &result.DeletedTrafficLogs},
		{"request_logs", &result.DeletedRequestLogs},
	}
	// 行数只用于返回统计；用只读连接在拿写锁前算，避免整表扫描占住写入。
	for _, item := range counters {
		if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+item.table).Scan(item.field); err != nil {
			return result, fmt.Errorf("统计 %s 清理行数失败: %w", item.table, err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	for _, table := range logTables {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return result, fmt.Errorf("删除日志表 %s 失败: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("提交日志清理事务失败: %w", err)
	}
	if err := initLogSchema(s.db); err != nil {
		return result, fmt.Errorf("重建日志表失败: %w", err)
	}
	result.Committed = true
	return result, nil
}

// purgeDay 分批删除某个本地日历日的日志；每批独立提交，写锁只占一批的时间。
func (s *Store) purgeDay(ctx context.Context, date string) (PurgeResult, error) {
	var result PurgeResult
	start, end, err := LocalDayRange(date)
	if err != nil {
		return result, err
	}
	counters := []*int64{&result.DeletedAppLogs, &result.DeletedTrafficLogs, &result.DeletedRequestLogs}
	for i, table := range dayTables {
		maxID, err := s.tableMaxID(ctx, table)
		if err != nil {
			return result, err
		}
		deleted, err := s.deleteDayRows(ctx, table, maxID, start, end, i > 0)
		if err != nil {
			return result, err
		}
		*counters[i] = deleted
	}
	result.Committed = true
	// 正文回收失败不影响已经提交的删除，错误通过存储状态与清理结果返回。
	if err := s.deleteUnreferencedBodies(ctx); err != nil {
		result.CompactionError = err.Error()
	}
	return result, nil
}

// tableMaxID 固定本次清理的行范围；清理当天时写入的新行不会被无限追上。
func (s *Store) tableMaxID(ctx context.Context, table string) (int64, error) {
	var id int64
	if err := s.readDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM `+table).Scan(&id); err != nil {
		return 0, fmt.Errorf("读取 %s 最大 ID 失败: %w", table, err)
	}
	return id, nil
}

// deleteDayRows 用主键游标分页删除，避免 OFFSET；indexed 为 true 时同步重建摘要索引。
func (s *Store) deleteDayRows(ctx context.Context, table string, maxID, start, end int64, indexed bool) (int64, error) {
	var total int64
	lastID := int64(0)
	for lastID < maxID {
		affected, upper, err := s.deleteDayBatch(ctx, table, lastID, maxID, start, end, indexed)
		if err != nil {
			return total, err
		}
		if affected == 0 {
			return total, nil
		}
		total += affected
		lastID = upper
		if affected < purgeDayBatch {
			return total, nil
		}
	}
	return total, nil
}

func (s *Store) deleteDayBatch(ctx context.Context, table string, after, maxID, start, end int64, indexed bool) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 差分层缓存可能指向本批删掉的正文基准，删除前先失效。
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, after, fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	window := `id > ? AND id <= ? AND unix_milli >= ? AND unix_milli < ?`
	var upper sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(id) FROM (SELECT id FROM `+table+` WHERE `+window+` ORDER BY id LIMIT ?)`,
		after, maxID, start, end, purgeDayBatch).Scan(&upper); err != nil {
		return 0, after, fmt.Errorf("读取 %s 待清理行失败: %w", table, err)
	}
	if !upper.Valid {
		return 0, after, nil
	}
	var outcome sql.Result
	if indexed {
		outcome, err = deleteIndexedLogRows(ctx, tx, table, window, after, upper.Int64, start, end)
	} else {
		outcome, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+window, after, upper.Int64, start, end)
	}
	if err != nil {
		return 0, after, fmt.Errorf("清理 %s 失败: %w", table, err)
	}
	affected, err := outcome.RowsAffected()
	if err != nil {
		return 0, after, fmt.Errorf("读取 %s 清理结果失败: %w", table, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, after, fmt.Errorf("提交日志清理事务失败: %w", err)
	}
	return affected, upper.Int64, nil
}

// deleteUnreferencedBodies 删除不再被引用、也不是差分基准的正文。
// 差分基准要等引用它的差分行先消失，所以循环到没有可删正文为止。
func (s *Store) deleteUnreferencedBodies(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearDeltaBasesLocked()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始日志清理事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	for {
		outcome, err := tx.ExecContext(ctx, `DELETE FROM traffic_bodies
			WHERE NOT EXISTS (SELECT 1 FROM traffic_body_refs r WHERE r.body_hash = traffic_bodies.body_hash)
			AND NOT EXISTS (SELECT 1 FROM traffic_bodies d WHERE d.base_hash = traffic_bodies.body_hash)`)
		if err != nil {
			return fmt.Errorf("清理无引用正文失败: %w", err)
		}
		deleted, err := outcome.RowsAffected()
		if err != nil {
			return fmt.Errorf("读取无引用正文清理结果失败: %w", err)
		}
		if deleted == 0 {
			return tx.Commit()
		}
	}
}

// 空闲页回收模式：0=无，1=完整，2=增量。
const autoVacuumIncremental = 2

// Compact 仅回收磁盘空间；重试压缩不会删除清理后新产生的日志。
func (s *Store) Compact(ctx context.Context) error {
	if s == nil || s.readOnly {
		return fmt.Errorf("日志存储不可写，无法压缩")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked(ctx)
}

func (s *Store) compactLocked(ctx context.Context) error {
	if s.autoVacuum == autoVacuumIncremental {
		if err := s.incrementalVacuum(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return err
		}
	}
	// 增量回收写入 WAL，回收之后 checkpoint 才会缩小主文件。
	var busy, logFrames, checkpointed int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("日志库 checkpoint 失败: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("日志库仍被读取占用，checkpoint 未完成")
	}
	if s.autoVacuum != autoVacuumIncremental {
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return fmt.Errorf("日志库 VACUUM 失败: %w", err)
		}
	}
	return nil
}

// incrementalVacuum 每回收一页就返回一行，必须迭代完成；Exec 只执行第一步。
func (s *Store) incrementalVacuum(ctx context.Context, query string) error {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("日志库增量回收失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("日志库增量回收失败: %w", err)
	}
	return nil
}
