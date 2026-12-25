package agentflow

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// loadTaskCapabilities 只读取本次任务涉及的客户端；原生默认模型不需要静态模型目录。
func (source *LocalSource) loadTaskCapabilities(ctx context.Context, tasks []nativeTask) error {
	if source.ClientCapabilities == nil {
		source.ClientCapabilities = make(map[string]InstalledAgent)
	}
	source.ClientCapabilities[source.Client] = source.Capabilities
	if source.LoadCapabilities == nil {
		return nil
	}
	sessions := make(map[string]string)
	for _, task := range tasks {
		if task.Client != "" {
			sessions[task.Session] = task.Client
		}
	}
	var clients []string
	models := make(map[string]bool)
	for _, task := range tasks {
		client := FirstNonEmpty(sessions[task.Session], source.Client)
		if _, exists := models[client]; !exists {
			clients = append(clients, client)
		}
		models[client] = models[client] || task.Model != ""
	}
	for _, client := range clients {
		if agent, ok := source.ClientCapabilities[client]; ok && (agent.Models != nil || !models[client]) {
			continue
		}
		started := time.Now()
		agent, err := source.LoadCapabilities(ctx, client, models[client])
		slog.Debug("[AgentFlow-Catalog] 客户端能力读取耗时", "client", client,
			"models", models[client], "elapsed_ms", time.Since(started).Milliseconds(), "success", err == nil)
		if err != nil {
			return fmt.Errorf("%w: 无法读取客户端 %s 的能力：%w", ErrInvalid, client, err)
		}
		source.ClientCapabilities[client] = agent
		if client == source.Client {
			source.Capabilities = agent
		}
	}
	return nil
}
