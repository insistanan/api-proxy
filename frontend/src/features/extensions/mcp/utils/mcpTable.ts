import type { McpServer } from '@/types'
import type { DiscoveredRow } from './mcpDiscovery'
import { AGENT_OPTIONS, configForAgent } from './mcpForm'

// 保留原数组下标，筛选后的编辑和删除仍作用于正确的草稿。
export type McpTableRow = { key: string; name: string; target?: string; variants?: string } & (
  | { server: McpServer; index: number; discovery?: undefined }
  | { server?: McpServer; discovery: DiscoveredRow }
)

const targetText = (server: McpServer) =>
  server.transport === 'stdio' ? [server.command ?? '', ...(server.args ?? [])].join(' ').trim() : (server.url ?? '')

const variantDetails = (server: McpServer) =>
  AGENT_OPTIONS.filter(agent => server.agentConfigs?.[agent.key])
    .map(agent => `${agent.label}：${targetText(configForAgent(server, agent.key))}`)
    .join('\n')

export function buildMcpRows(servers: McpServer[], discoveries: DiscoveredRow[]): McpTableRow[] {
  const rows: McpTableRow[] = servers.map((server, index) => ({
    key: `managed:${index}`,
    server,
    index,
    name: server.name,
    target: targetText(server),
    variants: server.agentConfigs ? variantDetails(server) : undefined
  }))
  for (const discovery of discoveries) {
    const { key, name, server, sources } = discovery
    rows.push({
      key,
      name,
      server,
      discovery,
      target: server && targetText(server),
      variants: server && sources.length > 1 ? variantDetails(server) : undefined
    })
  }
  return rows
}

// AI 搜索只发送主机名、命令名和包名，完整参数仅用于本地筛选。
function searchTarget(server?: McpServer) {
  if (!server) return ''
  if (server.url && URL.canParse(server.url)) return new URL(server.url).hostname
  const command = server.command?.split(/[\\/]/).pop() ?? ''
  const packageName = server.args?.find(
    arg => /^(@[\w.-]+\/)?[\w.-]*mcp[\w.-]*(@[\w.-]+)?$/i.test(arg) && !arg.startsWith('-')
  )
  return [command, packageName].filter(Boolean).join(' ')
}

const searchId = (row: McpTableRow) => JSON.stringify([row.discovery ? 'discovered' : 'managed', row.name])

export const mcpSearchItem = (row: McpTableRow) => ({
  id: searchId(row),
  title: row.name,
  content: searchTarget(row.server),
  group: row.discovery ? '从应用发现' : '已管理',
  tags: row.discovery?.sources ?? row.server?.agents ?? [],
  category: row.server?.transport ?? '从应用发现'
})

export function filterMcpRows(rows: McpTableRow[], ids: string[] | null, search: string | null) {
  if (ids !== null) {
    const byId = new Map(rows.map(row => [searchId(row), row]))
    rows = ids.flatMap(id => byId.get(id) ?? [])
  }
  const query = search?.trim().toLocaleLowerCase()
  if (!query) return rows
  return rows.filter(({ name, server, target, variants }) => {
    const details = server ? `${target} ${variants ?? variantDetails(server)}` : ''
    return `${name} ${details}`.toLocaleLowerCase().includes(query)
  })
}
