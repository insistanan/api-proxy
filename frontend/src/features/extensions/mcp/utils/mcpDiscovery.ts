import { connectionOf, identityKey, toPayload } from '@/features/extensions/mcp/utils/mcpForm'
import type { DetectedMcpServer, McpAdoption, McpAgentKey, McpConnection, McpServer } from '@/types'

export interface DiscoveredRow {
  key: string
  name: string
  server?: McpServer
  sources: McpAgentKey[]
  error?: string
  warning?: string
  conflict: boolean
}

export const sourceKey = (agent: McpAgentKey, name: string) => `${agent}:${name}`

export function discoverRows(
  detected: DetectedMcpServer[],
  baseline: McpServer[],
  drafts: McpServer[],
  changes: McpAdoption[]
): DiscoveredRow[] {
  const hiddenSources = new Set(changes.map(change => sourceKey(change.agent, change.server.name)))
  const draftKeys = new Set(drafts.map(identityKey))
  const seenNames = new Set(drafts.map(server => server.name))
  const conflicts = new Set<string>()
  const groups = new Map<string, DiscoveredRow>()

  for (const server of baseline) {
    for (const agent of server.agents) hiddenSources.add(sourceKey(agent, server.name))
  }
  for (const { agent, name, server, enabled, error, warning } of detected) {
    const source = sourceKey(agent, name)
    if (hiddenSources.has(source)) continue
    const key = server ? identityKey(server) : source
    if (server && draftKeys.has(key)) continue

    const group = groups.get(key)
    if (!group) {
      // 相同配置已归组或已在草稿中；剩下的同名条目才是冲突。
      if (seenNames.has(name)) conflicts.add(name)
      seenNames.add(name)
      groups.set(key, {
        key,
        name,
        sources: [agent],
        error,
        warning,
        conflict: false,
        server: server ? toPayload({ ...server, agentConfigs: { [agent]: connectionOf(server) } }) : undefined
      })
      continue
    }
    group.sources.push(agent)
    if (warning) group.warning = warning
    if (!group.server || !server) continue
    if (enabled && !group.server.agents.includes(agent)) group.server.agents.push(agent)
    group.server.agentConfigs = { ...group.server.agentConfigs, [agent]: connectionOf(server) }
  }

  const rows = [...groups.values()]
  for (const row of rows) row.conflict = conflicts.has(row.name)
  return rows.sort((a, b) => a.name.localeCompare(b.name))
}

export function withDetectedConfigs(servers: McpServer[], detected: DetectedMcpServer[]): McpServer[] {
  const byIdentity = new Map<string, Map<McpAgentKey, McpConnection>>()
  for (const { agent, name, server } of detected) {
    if (!server || server.name !== name) continue
    const key = identityKey(server)
    const variants = byIdentity.get(key)
    if (!variants) byIdentity.set(key, new Map([[agent, server]]))
    else if (!variants.has(agent)) variants.set(agent, server)
  }
  return servers.map(server => {
    const agentConfigs = { ...server.agentConfigs }
    // 已保存的应用差异优先，外部发现结果只补缺项。
    for (const [agent, config] of byIdentity.get(identityKey(server)) ?? []) {
      agentConfigs[agent] ??= connectionOf(config)
    }
    return toPayload({ ...server, agentConfigs })
  })
}
