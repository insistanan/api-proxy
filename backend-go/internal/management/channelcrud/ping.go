package channelcrud

import (
	"context"
	"insistanan/api-proxy/internal/infra/config"
	"sync"
	"time"
)

// Ping 只验证模型目录访问，不能据此保证推理能力或模型权限。
func (h *Service) pingChannel(ctx context.Context, channel *config.UpstreamConfig) map[string]any {
	keys := channel.GetEnabledAPIKeys()
	if !channel.HasEnabledConnections() {
		return map[string]any{"success": false, "latency": int64(0), "scope": "model_catalog", "status": "error", "error": "没有启用的上游地址或 API 密钥"}
	}
	key := keys[0]
	start := time.Now()
	_, err := h.discover(ctx, channel, key)
	result := map[string]any{"success": err == nil, "latency": time.Since(start).Milliseconds(), "scope": "model_catalog", "status": "healthy"}
	if err != nil {
		result["status"], result["error"] = "error", err.Error()
	}
	return result
}

func (h *Service) PingChannel(ctx context.Context, index int) (map[string]any, error) {
	channel, err := h.cfg.GetChannelAtIndex(string(h.kind), index)
	if err != nil {
		return nil, err
	}
	if channel == nil || config.GetChannelStatus(channel) == config.ChannelStatusDeleted {
		return nil, config.ErrChannelNotFound
	}
	return h.pingChannel(ctx, channel), nil
}

func (h *Service) PingAllChannels(ctx context.Context) ([]map[string]any, error) {
	list, _, err := h.cfg.GetChannelConfig(string(h.kind))
	if err != nil {
		return nil, err
	}
	// 一次任务最多八个探测；URL 回退在协议发现器内串行执行，不再嵌套启动协程。
	jobs := make(chan int)
	results := make([]map[string]any, len(list))
	var workers sync.WaitGroup
	for i := 0; i < min(8, len(list)); i++ {
		workers.Go(func() {
			for index := range jobs {
				if ctx.Err() != nil {
					continue
				}
				result := h.pingChannel(ctx, &list[index])
				result["id"], result["name"] = index, list[index].Name
				results[index] = result
			}
		})
	}
schedule:
	for i := range list {
		if config.GetChannelStatus(&list[i]) == config.ChannelStatusDeleted {
			continue
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
			break schedule
		}
	}
	close(jobs)
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	visible := make([]map[string]any, 0, len(results))
	for _, result := range results {
		if result != nil {
			visible = append(visible, result)
		}
	}
	return visible, nil
}
