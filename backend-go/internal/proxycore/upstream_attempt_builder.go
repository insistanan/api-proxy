package proxycore

import (
	"log"
	"net/http"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/types"
)

// 构建和交付沿用入口协议，指标和渠道操作采用实际选择的渠道。
func (req protocolRequest) buildProtocolAttempt(selection *scheduler.SelectionResult, urls []urlhealth.Candidate) UpstreamAttempt {
	c, cfg, sch, spec := req.c, req.cfgManager, req.channelScheduler, req.spec
	kind, index, up := selection.Kind, selection.ChannelIndex, selection.Upstream
	body, start := req.bodyBytes, req.startTime
	c.Request = c.Request.WithContext(upstreamcontrol.WithScope(c.Request.Context()))
	attempt := UpstreamAttempt{
		Context:            c,
		EnvConfig:          req.envCfg,
		ConfigManager:      cfg,
		ChannelScheduler:   sch,
		Kind:               kind,
		APIType:            spec.LogName,
		MetricsManager:     sch.MetricsManager(kind),
		Upstream:           up,
		RequestedModel:     req.model,
		AllowModelFailover: cfg.GetFuzzyModeEnabledForProtocol(string(kind)),
		RequestBody:        body,
		IsStream:           req.stream,
		URLResults:         urls,
		LogContext: AttemptLogContext{
			ChannelIndex:    index,
			Model:           req.model,
			ConversationID:  req.conversationID,
			LogStore:        sch.GetChannelLogStore(kind),
			RequestLogStore: c.Services.RequestLogs,
		},
	}
	attempt.NextAPIKey = func(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
		return cfg.GetNextAPIKey(up, failedKeys, spec.LogName)
	}
	if spec.BuildUpstreamRequest != nil {
		attempt.BuildRequest = func(c *ProxyContext, upstreamCopy *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			return spec.BuildUpstreamRequest(c, upstreamCopy, apiKey, body)
		}
	}
	if spec.HandleSuccess != nil {
		attempt.HandleSuccess = func(c *ProxyContext, resp *http.Response, upstreamCopy *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
			return spec.HandleSuccess(c, resp, upstreamCopy, apiKey, body, start)
		}
	}
	if spec.RequestTimeoutOverride != nil {
		if timeout := spec.RequestTimeoutOverride(body); timeout > 0 {
			attempt.RequestTimeoutOverride = timeout
		}
	}
	if up.BuiltinProvider == "" {
		attempt.DeprioritizeKey = keyDeprioritizer(cfg, kind, index, spec.LogName)
	}
	return attempt
}

func keyDeprioritizer(cfg *config.ConfigManager, kind scheduler.ChannelKind, index int, apiType string) func(string) {
	return func(apiKey string) {
		if err := cfg.MoveAPIKeyToBottomForKind(string(kind), index, apiKey); err != nil {
			log.Printf("[%s-Key] 警告: 密钥降级失败: %v", apiType, err)
		}
	}
}
