package conversation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/dialogue/internal/syncstate"
	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	defaultMaxIdle         = 7 * 24 * time.Hour
	defaultCleanupInterval = 10 * time.Minute
	retryMatchWindow       = 5 * time.Minute
)

type Observation struct {
	APIKind           string
	Model             string
	Stream            bool
	ConversationID    string
	Identity          Identity
	Transcript        Transcript
	FirstPrompt       string
	Prompts           []string
	ImageFingerprints []string
}

type RouteOverride struct {
	ChannelID    string    `json:"channelId"`
	Kind         string    `json:"kind"`
	ChannelIndex int       `json:"channelIndex"`
	ChannelName  string    `json:"channelName,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type ChannelRef struct {
	Kind         string    `json:"kind"`
	ChannelIndex int       `json:"channelIndex"`
	ChannelName  string    `json:"channelName,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// DeliveryTarget 记录成功交付的候选。在途和失败尝试只更新观测字段。
type DeliveryTarget struct {
	Kind         string    `json:"kind,omitempty"`
	ChannelID    string    `json:"channelId,omitempty"`
	ChannelIndex int       `json:"channelIndex,omitempty"`
	ChannelName  string    `json:"channelName,omitempty"`
	Model        string    `json:"model,omitempty"`
	DeliveredAt  time.Time `json:"-"` // 仅比较本进程内并发收尾的交付先后。
}

type Record struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name,omitempty"`
	APIKind              string         `json:"apiKind"`
	LastModel            string         `json:"lastModel,omitempty"`
	LastResolvedModel    string         `json:"lastResolvedModel,omitempty"`
	FirstPrompt          string         `json:"firstPrompt,omitempty"`
	Prompts              []string       `json:"prompts,omitempty"`
	Stream               bool           `json:"stream"`
	IsSending            bool           `json:"isSending"`
	ActiveRequests       int64          `json:"activeRequests,omitempty"`
	FirstSeenAt          time.Time      `json:"firstSeenAt"`
	LastSeenAt           time.Time      `json:"lastSeenAt"`
	LastRequestAt        time.Time      `json:"lastRequestAt"`
	LastCompletedAt      time.Time      `json:"lastCompletedAt,omitempty"`
	RequestCount         int64          `json:"requestCount"`
	ErrorCount           int64          `json:"errorCount"`
	LastError            string         `json:"lastError,omitempty"`
	RouteOverride        *RouteOverride `json:"routeOverride,omitempty"`
	LastResolved         *ChannelRef    `json:"lastResolved,omitempty"`
	LastDelivered        DeliveryTarget `json:"-"`
	ImageFingerprints    []string       `json:"imageFingerprints,omitempty"`
	ClientFamily         string         `json:"clientFamily,omitempty"`
	IdentitySource       string         `json:"identitySource,omitempty"`
	ParentConversationID string         `json:"parentConversationId,omitempty"`
	PersistenceError     string         `json:"persistenceError,omitempty"`

	stateDirty   bool
	stateVersion uint64
	identityKey  string
	lineage      lineageState
}

func (r *Record) RouteOverrideString() string {
	if r == nil || r.RouteOverride == nil {
		return ""
	}
	return strings.ToLower(strings.Join([]string{
		r.RouteOverride.Kind,
		fmt.Sprintf("%d", r.RouteOverride.ChannelIndex),
		r.RouteOverride.ChannelName,
	}, " "))
}

type Registry struct {
	// 需要两把锁时先取 dbWriteMu；Mark* 只使用 mu，不等待后台状态写入。
	dbWriteMu        syncstate.Mutex
	flushCh          chan struct{}
	mu               syncstate.Mutex
	records          map[string]*Record
	identityIndex    map[string]string
	frontierIndex    map[string]map[string]struct{}
	maxIdle          time.Duration
	cleanupInterval  func() time.Duration
	stopCh           chan struct{}
	doneCh           chan struct{}
	stopOnce         sync.Once
	stopErr          error
	stopped          bool
	store            *SQLiteStore
	maxCachedRecords int
	maxCacheBytes    int
	invalidators     map[string]func(string)
	history          HistoryPruner
}

func NewRegistry(cleanupInterval ...func() time.Duration) *Registry {
	return newRegistry(nil, cleanupInterval...)
}

func NewPersistentRegistry(dbPath string) (*Registry, error) {
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		return nil, err
	}
	registry, err := newPersistentRegistry(store)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	return registry, nil
}

func newRegistry(store *SQLiteStore, cleanupInterval ...func() time.Duration) *Registry {
	interval := func() time.Duration { return defaultCleanupInterval }
	if len(cleanupInterval) > 0 && cleanupInterval[0] != nil {
		interval = cleanupInterval[0]
	}
	r := &Registry{
		records:          make(map[string]*Record),
		identityIndex:    make(map[string]string),
		frontierIndex:    make(map[string]map[string]struct{}),
		maxIdle:          defaultMaxIdle,
		cleanupInterval:  interval,
		flushCh:          make(chan struct{}, 1),
		stopCh:           make(chan struct{}),
		doneCh:           make(chan struct{}),
		store:            store,
		maxCachedRecords: defaultCachedRecords,
		maxCacheBytes:    defaultCacheBytes,
		invalidators:     make(map[string]func(string)),
	}
	go r.cleanupLoop()
	return r
}

func (r *Registry) Stop() error {
	r.stopOnce.Do(func() {
		close(r.stopCh)
		<-r.doneCh
		r.dbWriteMu.Lock()
		defer r.dbWriteMu.Unlock()
		r.mu.Lock()
		r.stopped = true
		r.invalidateCachesLocked("")
		r.mu.Unlock()
		if r.store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			r.stopErr = errors.Join(r.flushStatesLocked(ctx), r.store.Close())
		}
	})
	return r.stopErr
}

func (r *Registry) clearParentReferencesLocked(parentID string) {
	for _, child := range r.records {
		if child != nil && child.lineage.ParentConversationID == parentID {
			child.lineage.ParentConversationID = ""
			child.ParentConversationID = ""
		}
	}
}

func (r *Registry) removeIdentityKeysLocked(recordID string) {
	for identityKey, currentRecordID := range r.identityIndex {
		if currentRecordID == recordID {
			delete(r.identityIndex, identityKey)
		}
	}
}

func buildExplicitIdentityKey(obs Observation) string {
	value := strings.TrimSpace(obs.Identity.ExplicitID)
	if value == "" {
		value = strings.TrimSpace(obs.ConversationID)
	}
	agentID := strings.TrimSpace(obs.Identity.AgentID)
	if value == "" && agentID == "" {
		return ""
	}
	return encodeExplicitIdentity(obs.APIKind, value, agentID)
}

func isPreviousResponseIdentity(identity Identity) bool {
	return strings.EqualFold(strings.TrimSpace(identity.Source), "previous_response")
}

func explicitIdentityKey(apiKind string, value string) string {
	return encodeExplicitIdentity(apiKind, strings.TrimSpace(value), "")
}

// 分量分别编码；只规范协议名，客户端不透明 ID 保留大小写及分隔符。
func encodeExplicitIdentity(apiKind, value, agentID string) string {
	return string(codec.MustMarshal([3]string{strings.ToLower(firstNonEmpty(strings.TrimSpace(apiKind), "unknown")), value, agentID}))
}
