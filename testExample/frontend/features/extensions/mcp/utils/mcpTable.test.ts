import { describe, expect, it } from 'vitest'
import { buildMcpRows, filterMcpRows, mcpSearchItem } from '@/features/extensions/mcp/utils/mcpTable'
import type { McpServer } from '@/types'

describe('MCP 列表筛选', () => {
  it('按搜索结果排序后仍引用原草稿下标，完整连接参数只参与本地筛选', () => {
    const local: McpServer = {
      name: 'local',
      transport: 'stdio',
      command: 'C:\\apps\\npx',
      args: ['demo-mcp', '--dir', 'workspace'],
      agents: []
    }
    const remote: McpServer = {
      name: 'remote',
      transport: 'http',
      url: 'https://example.com/path?project=demo',
      agents: []
    }
    const rows = buildMcpRows([local, remote], [])
    const items = rows.map(mcpSearchItem)
    expect(items.map(item => item.content)).toEqual(['npx demo-mcp', 'example.com'])
    const ids = items.map(item => item.id).reverse()
    expect(filterMcpRows(rows, ids, '')).toEqual([rows[1], rows[0]])
    expect(filterMcpRows(rows, ids, 'project=demo')).toMatchObject([{ index: 1, server: remote }])
    expect(filterMcpRows(rows, null, 'WORKSPACE')).toMatchObject([{ index: 0, server: local }])
    expect(filterMcpRows(rows, [], '')).toEqual([])
  })
})
