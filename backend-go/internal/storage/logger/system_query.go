package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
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
	limit = min(limit, maxSystemLogLimit)
	apiType := strings.ToLower(strings.TrimSpace(opts.APIType))

	query := `SELECT request_id FROM traffic_logs
		WHERE request_id != ''`
	args := make([]any, 0, 2)
	if apiType != "" {
		query += ` AND LOWER(api_type) = ?`
		args = append(args, apiType)
	}
	query += ` GROUP BY request_id ORDER BY MAX(unix_milli) DESC, MAX(id) DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志列表失败: %w", err)
	}
	requestIDs, err := sqlitedb.CollectColumn(rows, make([]string, 0, limit))
	if err != nil {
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
	return s.collectTrafficRows(rows, bounded, true)
}

func (s *Store) collectTrafficRows(rows *sql.Rows, bounded, includeURL bool) ([]TrafficLog, error) {
	count, bytes := 0, 0
	return sqlitedb.CollectValues(rows, []TrafficLog{}, func(row sqlitedb.Scanner) (TrafficLog, error) {
		entry, err := s.scanTrafficRow(row)
		if err == nil && bounded {
			count++
			bytes += len(entry.Body) + len(entry.HeadersJSON) + 512
			if includeURL {
				bytes += len(entry.URL)
			}
			if count > maxDetailTrafficRows || bytes > maxDetailTrafficBytes {
				err = ErrLogDetailTooLarge
			}
		}
		return entry, err
	})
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
	var reqMeta *requestLogMeta
	if len(requestLogs) > 0 {
		if len(metas) > 0 {
			// 有流量记录时 buildSystemLogSummary 仅使用最新尝试的 JSON 字段，直接复用内存中的 requestLogs，省一次 SQL。
			reqMeta, err = parseRequestLogMeta(requestLogs[len(requestLogs)-1])
			if err != nil {
				return nil, err
			}
		} else {
			requestMetas, err := s.loadRequestLogMeta(ctx, []string{requestID})
			if err != nil {
				return nil, err
			}
			reqMeta = requestMetas[requestID]
		}
	}
	summary := buildSystemLogSummary(requestID, metas, reqMeta)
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
	if strings.EqualFold(summary.APIType, "messages") {
		if err := s.attachThinking(ctx, trafficLogs, change); err != nil {
			return nil, err
		}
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

func loadTrafficRowMetaFrom(ctx context.Context, db sqlitedb.ListReader, requestIDs []string) (map[string][]trafficRowMeta, error) {
	placeholders, args := sqlInPlaceholders(requestIDs)
	query := `SELECT id, request_id, unix_milli, timestamp, phase, api_type, status_code, stream, truncated,
		CASE WHEN phase IN ('request_start', 'request_end') THEN body ELSE '' END
		FROM traffic_logs WHERE request_id IN (` + placeholders + `)
		ORDER BY unix_milli ASC, id ASC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询系统日志摘要失败: %w", err)
	}
	result := make(map[string][]trafficRowMeta, len(requestIDs))
	err = sqlitedb.VisitRows(rows, func(scan sqlitedb.Scanner) error {
		var row trafficRowMeta
		var streamValue, truncatedValue int
		var lifecycleBody string
		if err := scan.Scan(
			&row.ID, &row.RequestID, &row.UnixMilli, &row.Timestamp, &row.Phase, &row.APIType,
			&row.StatusCode, &streamValue, &truncatedValue, &lifecycleBody,
		); err != nil {
			return err
		}
		row.Stream, row.Truncated = streamValue != 0, truncatedValue != 0
		lifecycle, err := parseTrafficLifecycle(row.Phase, lifecycleBody)
		if err == nil {
			row.Lifecycle = lifecycle
			result[row.RequestID] = append(result[row.RequestID], row)
		}
		return err
	})
	return result, err
}

func (s *Store) loadRequestLogMeta(ctx context.Context, requestIDs []string) (map[string]*requestLogMeta, error) {
	return loadRequestLogMetaFrom(ctx, s.readDB, requestIDs)
}

func loadRequestLogMetaFrom(ctx context.Context, db sqlitedb.ListReader, requestIDs []string) (map[string]*requestLogMeta, error) {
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
	result := make(map[string]*requestLogMeta, len(requestIDs))
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var requestID string
		var payload []byte
		var id, stamp, firstAt int64
		var timestamp, apiType string
		if err := row.Scan(&id, &requestID, &stamp, &timestamp, &apiType, &payload, &firstAt); err != nil {
			return err
		}
		meta, err := parseRequestLogMeta(json.RawMessage(payload))
		if err == nil {
			meta.LogID, meta.UnixMilli, meta.FirstAt = id, stamp, firstAt
			meta.Timestamp, meta.APIType = timestamp, apiType
			result[requestID] = meta
		}
		return err
	})
	return result, err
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
	fallbackAPIType := ""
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
		if fallbackAPIType == "" {
			fallbackAPIType = row.APIType
		}
		if summary.APIType == "" && row.Phase == PhaseClientRequest && row.APIType != "" {
			summary.APIType = row.APIType
		}
		if row.Phase == PhaseUpstreamResponse || row.Phase == PhaseUpstreamHeaders {
			summary.StatusCode = row.StatusCode
		}
		summary.Stream = summary.Stream || row.Stream
		summary.Truncated = summary.Truncated || row.Truncated
	}
	if summary.APIType == "" {
		summary.APIType = fallbackAPIType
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
		applyLifecycleSummary(&summary, started, false)
		summary.Status = "processing"
		if meta != nil && meta.Retried {
			summary.Status = "retrying"
		}
	}
	if ended != nil {
		applyLifecycleSummary(&summary, ended, true)
		summary.EndedAt = ended.EndedAt
		summary.DurationMs = ended.DurationMs
		summary.ClientStatusCode = ended.ClientStatusCode
		summary.Status = ended.Status
		summary.StatusCode = ended.StatusCode
		summary.ErrorType = ended.ErrorType
		summary.ErrorMessage = ended.ErrorMessage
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

func applyLifecycleSummary(summary *SystemLogSummary, state *RequestLifecycle, ending bool) {
	summary.CompactionKind, summary.CompactionEvidence = state.CompactionKind, state.CompactionEvidence
	summary.PromptPreview = state.PromptPreview
	summary.ClientFamily = state.ClientFamily
	summary.IdentitySource = state.IdentitySource
	summary.Context = state.Context
	summary.RequestHash = state.RequestHash
	summary.Client = state.Client
	summary.StartedAt = state.StartedAt
	if summary.Model == "" {
		summary.Model = state.Model
	}
	if ending {
		if summary.AgentID == "" {
			summary.AgentID = state.AgentID
		}
		if summary.ParentAgentID == "" {
			summary.ParentAgentID = state.ParentAgentID
		}
		if summary.ConversationID == "" {
			summary.ConversationID = state.ConversationID
		}
		return
	}
	summary.AgentID, summary.ParentAgentID = state.AgentID, state.ParentAgentID
	if state.ConversationID != "" {
		summary.ConversationID = state.ConversationID
	}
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
