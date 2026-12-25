// 渠道日志环与请求日志存储。

package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/storage/logger"
)

type RequestLogEntry struct {
	AttemptLog
	ThinkingRepair     string             `json:"thinkingRepair,omitempty"`
	SearchUsage        map[string]float64 `json:"searchUsage,omitempty"`
	SearchChannelID    string             `json:"searchChannelId,omitempty"`
	Entry              string             `json:"entry"`
	StartedAt          int64              `json:"startedAt,omitempty"`
	UpstreamSent       *bool              `json:"upstreamSent,omitempty"`
	ResponseHeadersMs  *int64             `json:"responseHeadersMs,omitempty"`
	UpstreamStatusCode int                `json:"upstreamStatusCode,omitempty"`
	FirstTokenMs       int64              `json:"firstTokenMs,omitempty"`
	TPS                float64            `json:"tps,omitempty"`
	ResolvedModel      string             `json:"resolvedModel,omitempty"`
	Transform          string             `json:"transform,omitempty"`
	CacheTTL           string             `json:"cacheTTL,omitempty"`
	TPM                float64            `json:"tpm,omitempty"`
	BaseURL            string             `json:"baseUrl,omitempty"`
	KeyMask            string             `json:"keyMask,omitempty"`
	ConversationID     string             `json:"conversationId,omitempty"`
	ParentRequestID    string             `json:"parentRequestId,omitempty"`

	SentUpstreamModel             string `json:"sentUpstreamModel,omitempty"`
	UpstreamResponseModel         string `json:"upstreamResponseModel,omitempty"`
	UpstreamResponseModelConflict bool   `json:"upstreamResponseModelConflict,omitempty"`

	Availability *availability.Sample `json:"availability,omitempty"`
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

// SearchChannelActivity 汇总各搜索渠道最近 24 小时统计与最近 15 分钟 6 秒分段活跃度。
func (s *RequestLogStore) SearchChannelActivity(ctx context.Context, now time.Time) (map[string]logger.SearchChannelActivity, error) {
	if s == nil || s.logStore == nil {
		return map[string]logger.SearchChannelActivity{}, nil
	}
	return s.logStore.QuerySearchChannelActivity(ctx, now)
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

func decodeRequestLogEntries(payloads []json.RawMessage) []RequestLogEntry {
	entries := make([]RequestLogEntry, 0, len(payloads))
	for _, payload := range payloads {
		var entry RequestLogEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			continue
		}
		entry.APIType = normalizeRequestLogAPIType(entry.APIType)
		entry.Entry = normalizeRequestLogEntry(entry.Entry, entry.APIType)
		if entry.APIType == "search" {
			switch entry.Status {
			case "success":
				entry.Status = "completed"
			case "error":
				entry.Status = "failed"
			}
		}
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

const defaultChannelLogLimit = 200

// AttemptLog 保存同一次尝试在渠道和请求日志中共享的字段。
type AttemptLog struct {
	RequestID             string `json:"requestId"`
	AttemptID             string `json:"attemptId"`
	Timestamp             string `json:"timestamp"`
	Status                string `json:"status"`
	StatusCode            int    `json:"statusCode,omitempty"`
	Success               bool   `json:"success"`
	DurationMs            int64  `json:"durationMs"`
	APIType               string `json:"apiType"`
	Model                 string `json:"model,omitempty"`
	InputTokens           int    `json:"inputTokens,omitempty"`
	InputTotalTokens      int64  `json:"inputTotalTokens,omitempty"`
	OutputTokens          int    `json:"outputTokens,omitempty"`
	CacheCreationTokens   int    `json:"cacheCreationTokens,omitempty"`
	CacheReadTokens       int    `json:"cacheReadTokens,omitempty"`
	CacheCreation5mTokens int    `json:"cacheCreation5mTokens,omitempty"`
	CacheCreation1hTokens int    `json:"cacheCreation1hTokens,omitempty"`
	ChannelIndex          int    `json:"channelIndex"`
	ChannelName           string `json:"channelName,omitempty"`
	ErrorType             string `json:"errorType,omitempty"`
	ErrorMessage          string `json:"errorMessage,omitempty"`
	Retried               bool   `json:"retried"`
	Stream                bool   `json:"stream"`
}

type ChannelLog struct {
	AttemptLog
	BaseURL string `json:"baseUrl"`
	KeyMask string `json:"keyMask"`
}

type channelLogRing struct {
	items []*ChannelLog
	head  int // 满容量时下一个覆写槽位
}

type ChannelLogStore struct {
	mu    sync.RWMutex
	limit int
	logs  map[int]*channelLogRing
}

func NewChannelLogStore() *ChannelLogStore {
	return &ChannelLogStore{
		limit: defaultChannelLogLimit,
		logs:  make(map[int]*channelLogRing),
	}
}

func (s *ChannelLogStore) Record(logEntry *ChannelLog) {
	if s == nil || logEntry == nil {
		return
	}
	if logEntry.Timestamp == "" {
		logEntry.Timestamp = time.Now().Format(time.RFC3339Nano)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ring := s.logs[logEntry.ChannelIndex]
	if ring == nil {
		ring = &channelLogRing{}
		s.logs[logEntry.ChannelIndex] = ring
	}
	if len(ring.items) < s.limit {
		ring.items = append(ring.items, logEntry)
		return
	}
	ring.items[ring.head] = logEntry
	ring.head++
	if ring.head >= s.limit {
		ring.head = 0
	}
}

func (s *ChannelLogStore) Get(channelIndex int) []*ChannelLog {
	if s == nil {
		return nil
	}

	s.mu.RLock()
	ring := s.logs[channelIndex]
	if ring == nil || len(ring.items) == 0 {
		s.mu.RUnlock()
		return nil
	}
	n := len(ring.items)
	items := make([]*ChannelLog, n)
	if n < s.limit || ring.head == 0 {
		// 最新记录在尾部，逆序拷出以匹配原头部写入顺序。
		for i := 0; i < n; i++ {
			items[i] = ring.items[n-1-i]
		}
	} else {
		// ring.head-1 是最新记录，按时间逆序展开。
		out := 0
		for i := ring.head - 1; i >= 0; i-- {
			items[out] = ring.items[i]
			out++
		}
		for i := n - 1; i >= ring.head; i-- {
			items[out] = ring.items[i]
			out++
		}
	}
	s.mu.RUnlock()

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Timestamp > items[j].Timestamp
	})
	return items
}
