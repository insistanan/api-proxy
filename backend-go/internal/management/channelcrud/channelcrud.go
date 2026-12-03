// Package channelcrud 提供渠道目录探测，与 HTTP 接入无关。
package channelcrud

import (
	"context"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

type Service struct {
	cfg      *config.ConfigManager
	kind     scheduler.ChannelKind
	discover func(context.Context, *config.UpstreamConfig, string) (modelcatalog.ModelsResponse, error)
}

func New(cfg *config.ConfigManager, kind scheduler.ChannelKind) *Service {
	return &Service{cfg: cfg, kind: kind, discover: func(ctx context.Context, ch *config.UpstreamConfig, key string) (modelcatalog.ModelsResponse, error) {
		return modelcatalog.DiscoverUpstreamModels(ctx, cfg, ch, key)
	}}
}
