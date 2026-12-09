package channels

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/cachekeepalive"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

// GetChannelMetricsWithKind 获取指定一等公民渠道类型的指标
func GetChannelMetricsWithKind(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager, kind scheduler.ChannelKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		upstreams, _, err := cfgManager.GetChannelConfig(string(kind))
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}

		result := make([]gin.H, 0, len(upstreams))
		for i, upstream := range upstreams {
			if config.GetChannelStatus(&upstream) == config.ChannelStatusDeleted {
				continue
			}
			result = append(result, channelMetricsItem(metricsManager, i, &upstream, upstream.GetAllBaseURLs()))
		}

		c.JSON(200, result)
	}
}

func channelMetricsItem(manager *metrics.MetricsManager, index int, upstream *config.UpstreamConfig, baseURLs []string) gin.H {
	resp := manager.ToResponseMultiURL(index, baseURLs, upstream.APIKeys, 0, upstream.HistoricalAPIKeys)
	item := gin.H{
		"channelIndex":        index,
		"channelName":         upstream.Name,
		"requestCount":        resp.RequestCount,
		"successCount":        resp.SuccessCount,
		"failureCount":        resp.FailureCount,
		"successRate":         resp.SuccessRate,
		"errorRate":           resp.ErrorRate,
		"consecutiveFailures": resp.ConsecutiveFailures,
		"latency":             resp.Latency,
		"keyMetrics":          resp.KeyMetrics,
		"timeWindows":         resp.TimeWindows,
	}
	if resp.LastSuccessAt != nil {
		item["lastSuccessAt"] = *resp.LastSuccessAt
	}
	if resp.LastFailureAt != nil {
		item["lastFailureAt"] = *resp.LastFailureAt
	}
	if resp.CircuitBrokenAt != nil {
		item["circuitBrokenAt"] = *resp.CircuitBrokenAt
	}
	return item
}

// ResumeChannelByKind 恢复指定一等公民渠道的熔断状态
func ResumeChannelByKind(sch *scheduler.ChannelScheduler, cfg *config.ConfigManager, kind scheduler.ChannelKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"error": "Invalid channel ID"})
			return
		}

		channel, err := cfg.GetChannelAtIndex(string(kind), id)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		if channel == nil || config.GetChannelStatus(channel) == config.ChannelStatusDeleted {
			c.JSON(404, gin.H{"error": "渠道不存在或已删除"})
			return
		}
		if expected := c.GetHeader("X-Channel-ID"); expected == "" || channel.ID != expected {
			c.JSON(409, gin.H{"error": config.ErrChannelIdentityConflict.Error()})
			return
		}
		sch.ResetChannelMetrics(id, kind)

		c.JSON(200, gin.H{
			"success": true,
			"message": "渠道已恢复，熔断状态已重置（历史统计保留）",
		})
	}
}

// GetSchedulerStats 获取调度器统计信息
func GetSchedulerStats(sch *scheduler.ChannelScheduler) gin.HandlerFunc {
	return func(c *gin.Context) {
		kind := scheduler.ChannelKindMessages
		switch strings.ToLower(c.Query("type")) {
		case "", "messages":
		case "responses":
			kind = scheduler.ChannelKindResponses
		case "gemini":
			kind = scheduler.ChannelKindGemini
		case "chat":
			kind = scheduler.ChannelKindChat
		case "images":
			kind = scheduler.ChannelKindImages
		case "embeddings":
			kind = scheduler.ChannelKindEmbeddings
		case "decisions":
			kind = scheduler.ChannelKindDecisions
		default:
			c.JSON(400, gin.H{"error": "不支持的统计协议"})
			return
		}

		c.JSON(200, schedulerStats(sch, kind))
	}
}

func schedulerStats(sch *scheduler.ChannelScheduler, kind scheduler.ChannelKind) gin.H {
	manager := sch.MetricsManager(kind)
	return gin.H{
		"multiChannelMode":    sch.IsMultiChannelMode(kind),
		"activeChannelCount":  sch.GetActiveChannelCount(kind),
		"traceAffinityCount":  sch.GetTraceAffinityManager().SizeForKind(string(kind)),
		"traceAffinityTTL":    sch.GetTraceAffinityManager().GetTTL().String(),
		"failureThreshold":    manager.GetFailureThreshold() * 100,
		"windowSize":          manager.GetWindowSize(),
		"circuitRecoveryTime": manager.GetCircuitRecoveryTime().String(),
	}
}

// MetricsHistoryResponse 历史指标响应
type MetricsHistoryResponse struct {
	ChannelIndex int                        `json:"channelIndex"`
	ChannelName  string                     `json:"channelName"`
	DataPoints   []metrics.HistoryDataPoint `json:"dataPoints"`
}

// GetChannelMetricsHistoryByKind 获取指定一等公民渠道的指标历史数据
func GetChannelMetricsHistoryByKind(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager, kind scheduler.ChannelKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		window, ok := readHistoryRange(c, historyRangeOptions{defaultDuration: "24h"})
		if !ok {
			return
		}

		upstreams, _, err := cfgManager.GetChannelConfig(string(kind))
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}

		result := make([]MetricsHistoryResponse, 0, len(upstreams))
		for i, upstream := range upstreams {
			if config.GetChannelStatus(&upstream) == config.ChannelStatusDeleted {
				continue
			}
			dataPoints := metricsManager.GetHistoricalStatsMultiURL(upstream.GetAllBaseURLs(), channelHistoryKeys(upstream), i, window.duration, window.interval)

			result = append(result, MetricsHistoryResponse{
				ChannelIndex: i,
				ChannelName:  upstream.Name,
				DataPoints:   dataPoints,
			})
		}

		c.JSON(200, result)
	}
}

// ChannelKeyMetricsHistoryResponse Key 级别历史指标响应
type ChannelKeyMetricsHistoryResponse struct {
	ChannelIndex int                       `json:"channelIndex"`
	ChannelName  string                    `json:"channelName"`
	Keys         []KeyMetricsHistoryResult `json:"keys"`
}

// KeyMetricsHistoryResult 单个 Key 的历史数据
type KeyMetricsHistoryResult struct {
	KeyMask    string                        `json:"keyMask"`
	Color      string                        `json:"color"`
	DataPoints []metrics.KeyHistoryDataPoint `json:"dataPoints"`
}

// Key 颜色配置（与前端一致）
var keyColors = []string{
	"#3b82f6", // Blue - Primary
	"#f97316", // Orange - Backup 1
	"#10b981", // Emerald - Backup 2
	"#8b5cf6", // Violet - Fallback
	"#ec4899", // Pink - Canary
}

// GetChannelKeyMetricsHistoryByKind 获取指定一等公民渠道下各 Key 的历史数据
func GetChannelKeyMetricsHistoryByKind(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager, kind scheduler.ChannelKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		window, ok := readHistoryRange(c, historyRangeOptions{defaultDuration: "6h", allowToday: true})
		if !ok {
			return
		}

		channelID, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"error": "Invalid channel ID"})
			return
		}

		upstream, err := cfgManager.GetChannelAtIndex(string(kind), channelID)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}

		if upstream == nil {
			c.JSON(400, gin.H{"error": "Channel not found"})
			return
		}

		const maxDisplayKeys = 10
		baseURLs := upstream.GetAllBaseURLs()
		keyInfos := metricsManager.GetChannelKeyUsageInfoMultiURL(baseURLs, channelHistoryKeys(*upstream), channelID)
		displayKeys := metrics.SelectTopKeys(keyInfos, maxDisplayKeys)

		result := ChannelKeyMetricsHistoryResponse{
			ChannelIndex: channelID,
			ChannelName:  upstream.Name,
			Keys:         make([]KeyMetricsHistoryResult, 0, len(displayKeys)),
		}

		for i, keyInfo := range displayKeys {
			dataPoints := metricsManager.GetKeyHistoricalStatsMultiURL(baseURLs, keyInfo.APIKey, channelID, window.duration, window.interval)
			// 摘要标识避免相同前缀的密钥曲线重名。
			digest := sha256.Sum256([]byte(keyInfo.APIKey))

			result.Keys = append(result.Keys, KeyMetricsHistoryResult{
				KeyMask:    fmt.Sprintf("Key-%x", digest[:6]),
				Color:      keyColors[i%len(keyColors)],
				DataPoints: dataPoints,
			})
		}

		c.JSON(200, result)
	}
}

func channelHistoryKeys(upstream config.UpstreamConfig) []string {
	keys := make([]string, 0, len(upstream.APIKeys)+len(upstream.HistoricalAPIKeys))
	seen := make(map[string]bool)
	for _, group := range [][]string{upstream.APIKeys, upstream.HistoricalAPIKeys} {
		for _, key := range group {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// GetChannelDashboard 获取渠道仪表盘数据（合并 channels + metrics + stats）
// 通过 kind 参数直接指定渠道类型，不再依赖 ?type= 查询参数
func GetChannelDashboard(cfgManager *config.ConfigManager, sch *scheduler.ChannelScheduler, keepalive *cachekeepalive.Manager, kind scheduler.ChannelKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		upstreams, loadBalance, err := cfgManager.GetChannelConfig(string(kind))
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		metricsManager := sch.MetricsManager(kind)

		channels := config.ChannelListToDTO(upstreams)
		circuitSnapshots := sch.GetCircuitSnapshotForKind(kind)
		keepaliveCounts := keepalive.ActiveChannels()
		metricsResult := make([]gin.H, 0, len(upstreams))
		recentActivity := make([]*metrics.ChannelRecentActivity, 0, len(upstreams))
		for i, upstream := range upstreams {
			if config.GetChannelStatus(&upstream) == config.ChannelStatusDeleted {
				continue
			}
			baseURLs := upstream.GetAllBaseURLs()
			item := channelMetricsItem(metricsManager, i, &upstream, baseURLs)
			activity := sch.ActiveChannelActivity(kind, upstream.ID)
			item["activeConversations"] = activity.Conversations
			item["activeKeepaliveSessions"] = keepaliveCounts[upstream.ID]
			item["activeBranches"] = activity.Branches
			item["sharedConcurrency"] = cfgManager.ChannelAdmission(&upstream)
			item["unidentifiedBranchConversations"] = activity.UnidentifiedConversations

			// 渠道级熔断状态（internal/orchestration/circuit 运行时态；无记录时为 closed 零值）
			if snap, ok := circuitSnapshots[i]; ok {
				item["circuitState"] = snap.State
				item["circuitConsecutiveFailures"] = snap.ConsecutiveFailures
				if snap.LastOpenedAt != "" {
					item["circuitOpenedAt"] = snap.LastOpenedAt
				}
			} else {
				item["circuitState"] = "closed"
				item["circuitConsecutiveFailures"] = 0
			}

			metricsResult = append(metricsResult, item)
			recentActivity = append(recentActivity, metricsManager.GetRecentActivityMultiURL(i, baseURLs, upstream.APIKeys))
		}

		dashboard := gin.H{
			"channels":       channels,
			"loadBalance":    loadBalance,
			"metrics":        metricsResult,
			"stats":          schedulerStats(sch, kind),
			"recentActivity": recentActivity,
		}
		if config.IsConversationChannelKind(string(kind)) {
			// 本协议复用 recentActivity，其他协议用全局唯一的渠道 ID，避免相同索引串线。
			foreign := make(map[string]*metrics.ChannelRecentActivity)
			for _, ref := range cfgManager.OtherPublicPoolChannels(string(kind)) {
				manager := sch.MetricsManager(scheduler.ChannelKind(ref.Kind))
				if manager == nil {
					c.JSON(500, gin.H{"error": fmt.Sprintf("公共池渠道 %q 的 %s 指标未初始化", ref.Upstream.Name, ref.Kind)})
					return
				}
				if a := manager.GetNonemptyRecentActivityMultiURL(ref.Index, ref.Upstream.GetAllBaseURLs(), ref.Upstream.APIKeys); a != nil {
					foreign[ref.Upstream.ID] = a
				}
			}
			dashboard["otherPoolActivity"] = foreign
		}
		c.JSON(200, dashboard)
	}
}

// GetGeminiChannelMetricsHistory 获取 Gemini 渠道指标历史数据（用于时间序列图表）
// 已收敛：与 GetChannelMetricsHistoryByKind 完全同构，直接委托 Gemini 渠道类型。
func GetGeminiChannelMetricsHistory(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager) gin.HandlerFunc {
	return GetChannelMetricsHistoryByKind(metricsManager, cfgManager, scheduler.ChannelKindGemini)
}

// GetGeminiChannelKeyMetricsHistory 获取 Gemini 渠道下各 Key 的历史数据（用于 Key 趋势图表）
// GET /api/gemini/channels/:id/keys/metrics/history?duration=6h
func GetGeminiChannelKeyMetricsHistory(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager) gin.HandlerFunc {
	return GetChannelKeyMetricsHistoryByKind(metricsManager, cfgManager, scheduler.ChannelKindGemini)
}

// GetGeminiChannelMetrics 获取 Gemini 渠道指标
// 已收敛：与 GetChannelMetricsWithKind 完全同构，直接委托 Gemini 渠道类型。
func GetGeminiChannelMetrics(metricsManager *metrics.MetricsManager, cfgManager *config.ConfigManager) gin.HandlerFunc {
	return GetChannelMetricsWithKind(metricsManager, cfgManager, scheduler.ChannelKindGemini)
}
