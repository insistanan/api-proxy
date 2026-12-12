package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/storage/logger"
)

const defaultRequestLogLimit = 50

type RequestLogEntry struct {
	SearchUsage           map[string]float64 `json:"searchUsage,omitempty"`
	SearchChannelID       string             `json:"searchChannelId,omitempty"`
	RequestID             string             `json:"requestId"`
	AttemptID             string             `json:"attemptId"`
	Timestamp             string             `json:"timestamp"`
	APIType               string             `json:"apiType"`
	Entry                 string             `json:"entry"`
	Status                string             `json:"status"`
	StatusCode            int                `json:"statusCode,omitempty"`
	Success               bool               `json:"success"`
	DurationMs            int64              `json:"durationMs"`
	StartedAt             int64              `json:"startedAt,omitempty"`
	UpstreamSent          *bool              `json:"upstreamSent,omitempty"`
	ResponseHeadersMs     *int64             `json:"responseHeadersMs,omitempty"`
	UpstreamStatusCode    int                `json:"upstreamStatusCode,omitempty"`
	FirstTokenMs          int64              `json:"firstTokenMs,omitempty"`
	TPS                   float64            `json:"tps,omitempty"`
	Model                 string             `json:"model,omitempty"`
	ResolvedModel         string             `json:"resolvedModel,omitempty"`
	Transform             string             `json:"transform,omitempty"`
	InputTokens           int                `json:"inputTokens,omitempty"`
	InputTotalTokens      int64              `json:"inputTotalTokens,omitempty"`
	OutputTokens          int                `json:"outputTokens,omitempty"`
	CacheCreationTokens   int                `json:"cacheCreationTokens,omitempty"`
	CacheReadTokens       int                `json:"cacheReadTokens,omitempty"`
	CacheCreation5mTokens int                `json:"cacheCreation5mTokens,omitempty"`
	CacheCreation1hTokens int                `json:"cacheCreation1hTokens,omitempty"`
	CacheTTL              string             `json:"cacheTTL,omitempty"`
	TPM                   float64            `json:"tpm,omitempty"`
	ChannelIndex          int                `json:"channelIndex"`
	ChannelName           string             `json:"channelName,omitempty"`
	BaseURL               string             `json:"baseUrl,omitempty"`
	KeyMask               string             `json:"keyMask,omitempty"`
	ErrorType             string             `json:"errorType,omitempty"`
	ErrorMessage          string             `json:"errorMessage,omitempty"`
	Retried               bool               `json:"retried"`
	Stream                bool               `json:"stream"`
	ConversationID        string             `json:"conversationId,omitempty"`
	ParentRequestID       string             `json:"parentRequestId,omitempty"`

	Availability *availability.Sample `json:"availability,omitempty"`
}

type RequestLogListOptions struct {
	APIType string
	Limit   int
	// From/To 为 unix 毫秒时间范围（0 表示不限制）；与 Limit 同时使用时返回区间内最近 Limit 条。
	From int64
	To   int64
}

type RequestLogStore struct {
	logStore *logger.Store
}

func NewRequestLogStore(logStore *logger.Store) *RequestLogStore {
	return &RequestLogStore{logStore: logStore}
}

// ChannelAvailability 复用日志中的真实观测，不发起上游探测。
func (s *RequestLogStore) ChannelAvailability(ctx context.Context, kind, channelID string, now time.Time) ([]availability.Aggregate, error) {
	if s == nil || s.logStore == nil {
		return nil, fmt.Errorf("可用性日志存储未初始化")
	}
	return s.logStore.QueryChannelAvailability(ctx, kind, channelID, now)
}

func (s *RequestLogStore) Record(entry RequestLogEntry) {
	if s == nil || s.logStore == nil {
		return
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().Format(time.RFC3339Nano)
	}
	entry.APIType = normalizeRequestLogAPIType(entry.APIType)
	entry.BaseURL = upstreamreq.RedactURL(entry.BaseURL)
	entry.Entry = normalizeRequestLogEntry(entry.Entry, entry.APIType)
	if entry.TPM == 0 {
		entry.TPM = calculateRequestLogTPM(entry)
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		log.Printf("[RequestLog-Record] 请求日志编码失败: %v", err)
		return
	}
	if err := s.logStore.RecordRequest(logger.RequestLogRecord{
		Timestamp:    entry.Timestamp,
		RequestID:    entry.RequestID,
		APIType:      entry.APIType,
		Payload:      payload,
		Availability: entry.Availability,
	}); err != nil {
		log.Printf("[RequestLog-Record] 请求日志入队失败: %v", err)
	}
}

// List 读取最近的流量日志。
func (s *RequestLogStore) List(opts RequestLogListOptions) ([]RequestLogEntry, error) {
	if s == nil || s.logStore == nil {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 || limit > defaultRequestLogLimit {
		limit = defaultRequestLogLimit
	}
	payloads, err := s.logStore.QueryRequestLogs(context.Background(), logger.QueryOptions{
		APIType: normalizeRequestLogAPIType(opts.APIType),
		Limit:   limit,
		From:    opts.From,
		To:      opts.To,
	})
	if err != nil {
		return nil, err
	}
	return decodeRequestLogEntries(payloads), nil
}

func decodeRequestLogEntries(payloads []json.RawMessage) []RequestLogEntry {
	entries := make([]RequestLogEntry, 0, len(payloads))
	for _, payload := range payloads {
		var entry RequestLogEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			continue
		}
		entry.APIType = normalizeRequestLogAPIType(entry.APIType)
		entry.Entry = normalizeRequestLogEntry(entry.Entry, entry.APIType)
		entries = append(entries, entry)
	}
	return entries
}

// ListPage 使用请求上下文执行服务端筛选、排序和分页，不把整段历史加载到浏览器。
func (s *RequestLogStore) ListPage(ctx context.Context, opts logger.RequestLogPageOptions) ([]RequestLogEntry, int64, error) {
	if s == nil || s.logStore == nil {
		return []RequestLogEntry{}, 0, nil
	}
	opts.APIType = normalizeRequestLogAPIType(opts.APIType)
	page, err := s.logStore.QueryRequestLogPage(ctx, opts)
	if err != nil {
		return nil, 0, err
	}
	return decodeRequestLogEntries(page.Payloads), page.Total, nil
}

func (s *RequestLogStore) Close() {
}

func normalizeRequestLogAPIType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "claude", "message", "messages":
		return "messages"
	case "codex", "response", "responses":
		return "responses"
	case "gemini":
		return "gemini"
	case "chat", "openai":
		return "chat"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func normalizeRequestLogEntry(entry string, apiType string) string {
	entry = strings.ToLower(strings.TrimSpace(entry))
	if entry != "" {
		return entry
	}
	switch normalizeRequestLogAPIType(apiType) {
	case "messages":
		return "claude"
	case "responses":
		return "codex"
	case "gemini":
		return "gemini"
	case "chat":
		return "chat"
	default:
		return apiType
	}
}

func calculateRequestLogTPM(entry RequestLogEntry) float64 {
	totalTokens := entry.InputTokens + entry.OutputTokens
	if totalTokens <= 0 || entry.DurationMs <= 0 {
		return 0
	}
	return float64(totalTokens) * 60000 / float64(entry.DurationMs)
}
