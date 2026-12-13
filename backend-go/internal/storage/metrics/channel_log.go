package metrics

import (
	"sort"
	"sync"
	"time"
)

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
