package scheduler

import (
	"maps"
	"sync"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/circuit"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/storage/metrics"
)

// ChannelScheduler 多渠道调度器
type ChannelScheduler struct {
	mu                   sync.RWMutex
	configManager        *config.ConfigManager
	metricsManagers      map[ChannelKind]*metrics.MetricsManager // 各渠道类型对应的指标管理器
	channelLogStores     map[ChannelKind]*metrics.ChannelLogStore
	traceAffinity        *session.TraceAffinityManager
	baseURLAffinity      *session.BaseURLAffinityManager
	conversationRegistry *conversation.Registry
	urlManager           *urlhealth.URLManager   // URL 管理器（非阻塞，动态排序）
	profileManager       *metrics.ProfileManager // 性能画像管理器
	circuitManager       *circuit.Manager        // 渠道级三态熔断器（nil 表示未启用）
	// inFlightByKind 记录选渠后、真正发出上游请求前的在途预留。
	// 用于许可生命周期和在途观测，不参与渠道排序。
	inFlightByKind map[ChannelKind]map[int]int64
	// 按稳定渠道、对话和分支身份引用计数，同一分支的重试或并行请求只计一次；
	// 缺少分支标识的请求无法判断是否同属一个分支，逐个请求计数。
	activeConversations map[channelIdentity]map[channelConversation]int
	unidentifiedSeq     uint64
	// branchQueues 保存新分支的等待队列和近期发过请求的已识别分支。
	branchQueues map[channelIdentity]*branchQueue

	// stopOnce 保证聚合停止只执行一次，下属组件也支持并发停止并等待任务退出。
	stopOnce sync.Once
}

type channelIdentity struct {
	kind ChannelKind
	id   string
}

type channelConversation struct {
	conversationID string
	branchKey      string
	// unidentifiedSeq 非零表示该请求缺少分支标识，按请求独立占用一个分支额度。
	unidentifiedSeq uint64
}

// ChannelActivity 是同一渠道当前会话、分支数量与识别完整性的原子快照。
type ChannelActivity struct {
	Conversations int
	Branches      int
	// UnidentifiedConversations 表示仍有请求未提供稳定分支标识的会话数。
	UnidentifiedConversations int
	// Queued 是等待分支名额的新分支请求数。
	Queued int
}

// ActiveChannelActivity 在同一个快照中统计独立会话与分支，避免并发释放导致口径不一致。
func (s *ChannelScheduler) ActiveChannelActivity(kind ChannelKind, channelID string) ChannelActivity {
	if s == nil {
		return ChannelActivity{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := channelIdentity{kind: kind, id: channelID}
	activity := channelActivity(s.activeConversations[key])
	if queue := s.branchQueues[key]; queue != nil {
		activity.Queued = len(queue.waiters)
	}
	return activity
}

func channelActivity(active map[channelConversation]int) ChannelActivity {
	conversations := make(map[string]struct{})
	unidentified := make(map[string]struct{})
	for activity := range active {
		conversations[activity.conversationID] = struct{}{}
		if activity.unidentifiedSeq != 0 {
			unidentified[activity.conversationID] = struct{}{}
		}
	}
	return ChannelActivity{Conversations: len(conversations), Branches: len(active), UnidentifiedConversations: len(unidentified)}
}

// ChannelKind 标识调度器所处理的渠道类型
// 注意：这里的 kind 与 upstream.ServiceType（openai/claude/gemini）不同，
// kind 对应本代理对外暴露的七类渠道入口。
type ChannelKind string

const (
	ChannelKindMessages   ChannelKind = "messages"
	ChannelKindResponses  ChannelKind = "responses"
	ChannelKindGemini     ChannelKind = "gemini"
	ChannelKindChat       ChannelKind = "chat"
	ChannelKindImages     ChannelKind = "images"
	ChannelKindEmbeddings ChannelKind = "embeddings"
	ChannelKindDecisions  ChannelKind = "decisions"
)

// ChannelKinds 与配置模块共享渠道集合，返回独立切片供调用方遍历。
func ChannelKinds() []ChannelKind {
	names := config.ChannelKinds()
	kinds := make([]ChannelKind, 0, len(names))
	for _, name := range names {
		kinds = append(kinds, ChannelKind(name))
	}
	return kinds
}

// NewChannelScheduler 创建多渠道调度器
func NewChannelScheduler(
	cfgManager *config.ConfigManager,
	metricsByKind map[ChannelKind]*metrics.MetricsManager,
	traceAffinity *session.TraceAffinityManager,
	urlMgr *urlhealth.URLManager,
) *ChannelScheduler {
	logStores := make(map[ChannelKind]*metrics.ChannelLogStore)
	for _, kind := range ChannelKinds() {
		logStores[kind] = metrics.NewChannelLogStore()
	}
	return &ChannelScheduler{
		configManager:    cfgManager,
		metricsManagers:  maps.Clone(metricsByKind),
		channelLogStores: logStores,
		traceAffinity:    traceAffinity,
		baseURLAffinity:  session.NewBaseURLAffinityManager(),
		urlManager:       urlMgr,
		inFlightByKind:   make(map[ChannelKind]map[int]int64),
	}
}

// SetCircuitManager 注入渠道级熔断器管理器（internal/orchestration/circuit）。
// 由 main.go 在构造 scheduler 后调用；nil 表示不启用渠道级熔断。
func (s *ChannelScheduler) SetCircuitManager(manager *circuit.Manager) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.circuitManager = manager
}

// CircuitManager 返回渠道级熔断器管理器（可能为 nil；nil 表示未启用）。
func (s *ChannelScheduler) CircuitManager() *circuit.Manager {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.circuitManager
}

func (s *ChannelScheduler) getMetricsManager(kind ChannelKind) *metrics.MetricsManager {
	return s.metricsManagers[kind]
}

// Stop 停止调度器聚合的后台组件（各 MetricsManager 清理循环、Trace/BaseURL
// 亲和清理、性能画像更新），消除进程关闭后残留的 ticker goroutine。
// 幂等，可安全多次调用；必须在 main 关闭持久化存储（metricsStore 等）之前
// 调用，保证"先停数据生产者、再关存储"的顺序。
// 不含 conversationRegistry / sessionManager 等由 main 直接创建并 defer
// 停止的组件；URLManager 为纯内存计算，无后台循环。
func (s *ChannelScheduler) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		for _, mm := range s.metricsManagers {
			if mm != nil {
				mm.Stop()
			}
		}
		if s.traceAffinity != nil {
			s.traceAffinity.Stop()
		}
		if s.baseURLAffinity != nil {
			s.baseURLAffinity.Stop()
		}
		if s.profileManager != nil {
			s.profileManager.Stop()
		}
	})
}

func (s *ChannelScheduler) GetChannelLogStore(kind ChannelKind) *metrics.ChannelLogStore {
	return s.channelLogStores[kind]
}

func (s *ChannelScheduler) SetConversationRegistry(registry *conversation.Registry) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conversationRegistry = registry
}

func (s *ChannelScheduler) conversationRegistrySnapshot() *conversation.Registry {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.conversationRegistry
}

func (s *ChannelScheduler) SetProfileManager(pm *metrics.ProfileManager) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.profileManager = pm
}

func (s *ChannelScheduler) GetProfileManager() *metrics.ProfileManager {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.profileManager
}

// MetricsManager 按渠道类型返回对应的指标管理器，是外部取用指标管理器的唯一入口。
// 每种协议各有一份 MetricsManager 实例，调用方一律传 kind，不要在调用侧按 kind 分支。
func (s *ChannelScheduler) MetricsManager(kind ChannelKind) *metrics.MetricsManager {
	return s.getMetricsManager(kind)
}

func (s *ChannelScheduler) GetTraceAffinityManager() *session.TraceAffinityManager {
	return s.traceAffinity
}

func kindSchedulerLogPrefix(kind ChannelKind) string {
	switch kind {
	case ChannelKindResponses:
		return "Scheduler-Responses"
	case ChannelKindGemini:
		return "Scheduler-Gemini"
	case ChannelKindChat:
		return "Scheduler-Chat"
	case ChannelKindImages:
		return "Scheduler-Images"
	case ChannelKindEmbeddings:
		return "Scheduler-Embeddings"
	case ChannelKindDecisions:
		return "Scheduler-Decisions"
	default:
		return "Scheduler-Unknown"
	}
}
