import { computed, type Ref } from 'vue'
import type { McpAgentKey, McpServer, AgentStatus, DetectedMcpServer } from '@/types'
import { configKey, configForAgent } from '@/features/extensions/mcp/utils/mcpForm'
import { sourceKey } from '@/features/extensions/mcp/utils/mcpDiscovery'

export const toggleKey = (server: McpServer, agent: McpAgentKey) => `${agent}:${configKey(server)}`

export function useMcpDeployment(
  detected: Ref<DetectedMcpServer[]>,
  agentStatuses: Ref<AgentStatus[]>,
  baseline: Ref<McpServer[]>
) {
  const activeLabel = (agent: McpAgentKey) => {
    const status = agentStatuses.value.find(item => item.key === agent)
    if (!status || status.error) return '状态未知'
    return `${status.active} 个启用`
  }
  const detectedSources = computed(() => {
    const bySource = new Map<string, DetectedMcpServer>()
    const enabledConfigs = new Set<string>()
    for (const entry of detected.value) {
      const key = sourceKey(entry.agent, entry.name)
      if (!bySource.has(key)) bySource.set(key, entry)
      if (entry.enabled && entry.server) enabledConfigs.add(sourceKey(entry.agent, configKey(entry.server)))
    }
    return { bySource, enabledConfigs }
  })
  const actualEnabled = (server: McpServer, agent: McpAgentKey) =>
    detectedSources.value.enabledConfigs.has(sourceKey(agent, configKey(configForAgent(server, agent))))
  const toggleBlockReason = (server: McpServer, agent: McpAgentKey) => {
    const status = agentStatuses.value.find(item => item.key === agent)
    if (!status || status.error || !status.path) return status?.error || '应用配置状态未知，请刷新'
    const entry = detectedSources.value.bySource.get(sourceKey(agent, server.name))
    if (entry && (!entry.server || configKey(entry.server) !== configKey(configForAgent(server, agent))))
      return '该应用中存在不同的同名配置，请更名后再启用'
    return ''
  }

  const driftByName = computed(() => {
    const drift = new Map<string, boolean>()
    for (const server of baseline.value) {
      if (drift.has(server.name)) continue
      const changed = server.agents.some(agent => {
        if (agentStatuses.value.find(status => status.key === agent)?.error) return true
        const entry = detectedSources.value.bySource.get(sourceKey(agent, server.name))
        return !entry?.server || !entry.enabled || configKey(entry.server) !== configKey(configForAgent(server, agent))
      })
      drift.set(server.name, changed)
    }
    return drift
  })
  const hasDrift = (server: McpServer) => driftByName.value.get(server.name) ?? false
  return { activeLabel, detectedSources, actualEnabled, toggleBlockReason, hasDrift }
}
