package channels

import (
	"net/http"

	channelcrud "insistanan/api-proxy/internal/api/channels/crud"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

// ChannelRouteDeps 渠道管理路由注册所需的共享依赖。
type ChannelRouteDeps struct {
	Cfg           *config.ConfigManager
	Scheduler     *scheduler.ChannelScheduler
	MetricsByKind func(kind scheduler.ChannelKind) *metrics.MetricsManager
	// LogStoreByKind 渠道日志存储，由装配层注入。
	LogStoreByKind func(kind scheduler.ChannelKind) *metrics.ChannelLogStore
}

// ChannelRouteOptions 各渠道类型的路由差异点。
// 大多数端点（CRUD / key 管理 / pools / reorder / status / promotion / metrics / ping）
// 对所有渠道类型完全一致，下列字段用于装配已绑定协议的 handler：
//   - LoadBalance：该渠道类型是否注册 /{kind}/loadbalance 端点
//   - Dashboard：该渠道类型的 dashboard 实现（当前各协议共用按 kind 取快照的实现）
//   - SchedulerStats：该渠道类型是否注册 /{kind}/channels/scheduler/stats 端点
type ChannelRouteOptions struct {
	LoadBalance    bool
	Dashboard      http.HandlerFunc
	SchedulerStats http.HandlerFunc
}

// RegisterChannelRoutes 注册某一渠道类型的全部渠道管理 API 路由。
// 各协议共用配置操作与 HTTP handler，只通过 kind 选择对应的渠道集合。
func RegisterChannelRoutes(api common.Router, kind scheduler.ChannelKind, deps ChannelRouteDeps, opts ChannelRouteOptions) {
	crud := channelcrud.New(deps.Cfg, deps.Scheduler, kind)
	p := "/" + string(kind)
	mm := deps.MetricsByKind(kind)

	// 渠道 CRUD
	api.Get(p+"/channels", common.Handle(crud.GetUpstreams))
	api.Post(p+"/channels", common.Handle(crud.AddUpstream))
	api.Put(p+"/channels/{id}", common.Handle(crud.UpdateUpstream))
	api.Delete(p+"/channels/{id}", common.Handle(crud.DeleteUpstream))
	api.Get(p+"/channels/{id}/deletion-impact", GetChannelDeletionImpact(deps.Cfg, string(kind), false))
	api.Post(p+"/channels/{id}/keys", common.Handle(crud.AddApiKey))
	api.Delete(p+"/channels/{id}/keys", common.Handle(crud.DeleteApiKey))
	api.Post(p+"/channels/{id}/keys/top", common.Handle(crud.MoveApiKeyToTop))
	api.Post(p+"/channels/{id}/keys/bottom", common.Handle(crud.MoveApiKeyToBottom))

	// 渠道池
	kindName := string(kind)
	api.Get(p+"/pools", GetChannelPools(deps.Cfg, kindName))
	api.Post(p+"/pools", CreateChannelPool(deps.Cfg, kindName))
	api.Put(p+"/pools/layout", SaveChannelPoolLayout(deps.Cfg, kindName))
	api.Put(p+"/pools/{id}", UpdateChannelPool(deps.Cfg, kindName))
	api.Delete(p+"/pools/{id}", DeleteChannelPool(deps.Cfg, deps.Scheduler, kindName))
	api.Get(p+"/pools/{id}/deletion-impact", GetChannelDeletionImpact(deps.Cfg, kindName, true))

	// 多渠道调度 API
	api.Post(p+"/channels/reorder", common.Handle(crud.ReorderChannels))
	api.Post(p+"/channels/tidy", TidyProblemChannels(deps.Cfg, kind))
	api.Patch(p+"/channels/{id}/status", common.Handle(crud.SetChannelStatus))
	api.Post(p+"/channels/{id}/duplicate", DuplicateChannel(deps.Cfg, kind))
	api.Post(p+"/channels/{id}/resume", ResumeChannelByKind(deps.Scheduler, deps.Cfg, kind))
	api.Post(p+"/channels/{id}/promotion", common.Handle(crud.SetChannelPromotion))

	// 协议特有端点（可选）
	if opts.LoadBalance {
		api.Put(p+"/loadbalance", common.Handle(crud.UpdateLoadBalance))
	}
	if opts.Dashboard != nil {
		api.Get(p+"/channels/dashboard", opts.Dashboard)
	}
	if opts.SchedulerStats != nil {
		api.Get(p+"/channels/scheduler/stats", opts.SchedulerStats)
	}

	// 模型映射目标渠道
	api.Get(p+"/mapping-targets", ListMappingTargetChannels(deps.Cfg, deps.Scheduler, kind))
	api.Get(p+"/mapping-targets/{channelId}/models", ListMappingTargetChannelModels(deps.Cfg, kind))

	// 指标
	api.Get(p+"/channels/metrics", GetChannelMetricsWithKind(mm, deps.Cfg, kind))
	api.Get(p+"/channels/metrics/history", GetChannelMetricsHistoryByKind(mm, deps.Cfg, kind))
	api.Get(p+"/channels/{id}/keys/metrics/history", GetChannelKeyMetricsHistoryByKind(mm, deps.Cfg, kind))
	api.Get(p+"/channels/{id}/logs", GetChannelLogs(deps.LogStoreByKind(kind), deps.Cfg, kind))
	api.Get(p+"/global/stats/history", GetGlobalStatsHistory(mm))

	// Ping
	api.Get(p+"/ping/{id}", common.Handle(crud.PingChannel))
	api.Get(p+"/ping", common.Handle(crud.PingAllChannels))
}
