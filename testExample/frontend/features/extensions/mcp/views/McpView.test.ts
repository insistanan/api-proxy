import { afterEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, type Ref, type SetupContext } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { mcpApi } from '@/api/mcp'
import type { McpAdoption, McpAgentKey, McpListResponse, McpServer } from '@/types'
import McpView from '@/features/extensions/mcp/views/McpView.vue'

vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ generation: 0 }) }))

type State = {
  loadList: () => Promise<void>
  toggleServer: (server: McpServer, agent: McpAgentKey, enabled: boolean) => Promise<void>
  saveList: () => Promise<void>
  confirmDialog: Ref<{ message: string; onConfirm: () => Promise<void> }>
  servers: Ref<McpServer[]>
  baseline: Ref<McpServer[]>
  pendingChanges: Ref<McpAdoption[]>
  dirty: Ref<boolean>
  loaded: Ref<boolean>
  saveError: Ref<string>
  loadError: Ref<string>
}

async function setupView() {
  let state!: State
  const setup = (McpView as unknown as { setup: (props: object, context: SetupContext) => State }).setup
  await renderToString(
    createSSRApp({
      setup(props, context) {
        state = setup(props, context)
        return () => null
      }
    })
  )
  return state
}

const server: McpServer = { name: 'demo', transport: 'stdio', command: 'npx', args: ['demo'], agents: ['claude-code'] }
const listing = (managed = false): McpListResponse => ({
  revision: 'list-v1',
  servers: managed ? [{ ...server }] : [],
  agents: [
    {
      key: 'claude-code',
      name: 'Claude Code',
      path: '/claude.json',
      exists: true,
      count: 1,
      active: 1,
      revision: 'claude-v1'
    },
    { key: 'codex', name: 'Codex', path: '/config.toml', exists: false, count: 0, active: 0, revision: '' }
  ],
  detected: [{ name: 'demo', agent: 'claude-code', enabled: true, server }]
})

afterEach(() => vi.restoreAllMocks())

describe('MCP 统一管理', () => {
  it('从应用发现的条目可以一键启停，操作成功不会产生虚假的删除草稿', async () => {
    const refreshed = listing(true)
    refreshed.revision = 'list-v2'
    refreshed.servers[0] = { ...server, agents: [] }
    refreshed.detected[0] = { ...refreshed.detected[0]!, enabled: false }
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValueOnce(listing()).mockResolvedValueOnce(refreshed)
    const toggle = vi.spyOn(mcpApi, 'toggleMcp').mockResolvedValue({
      success: true,
      revision: 'list-v2',
      agents: [{ key: 'claude-code', name: 'Claude Code', path: '/claude.json', ok: true }]
    })
    const state = await setupView()
    await state.loadList()
    await state.toggleServer(server, 'claude-code', false)
    expect(toggle).toHaveBeenCalledWith(
      expect.objectContaining({
        revision: 'list-v1',
        agentRevision: 'claude-v1',
        agent: 'claude-code',
        enabled: false
      }),
      expect.any(AbortSignal)
    )
    expect(state.servers.value).toHaveLength(1)
    expect(state.servers.value[0]?.agents).toEqual([])
    expect(state.dirty.value).toBe(false)
  })

  it('新增草稿通过统一入口保存，失败保留草稿并要求重新核对', async () => {
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValue(listing())
    const save = vi.spyOn(mcpApi, 'saveMcp').mockRejectedValue(new Error('配置已被外部修改'))
    const state = await setupView()
    await state.loadList()
    state.servers.value.push({ ...server, agents: ['codex'] })
    await state.saveList()
    expect(save).not.toHaveBeenCalled()
    expect(state.confirmDialog.value.message).toContain('Codex')
    await state.confirmDialog.value.onConfirm()
    expect(save).toHaveBeenCalledWith(
      'list-v1',
      expect.arrayContaining([expect.objectContaining({ name: 'demo', agents: ['codex'] })]),
      [],
      expect.any(AbortSignal)
    )
    expect(state.servers.value).toHaveLength(1)
    expect(state.dirty.value).toBe(true)
    expect(state.loaded.value).toBe(false)
    expect(state.saveError.value).toContain('外部修改')
    await state.saveList()
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('部分应用保存失败时只保留未成功的来源及版本', async () => {
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValue(listing())
    vi.spyOn(mcpApi, 'saveMcp').mockResolvedValue({
      success: true,
      revision: 'list-v2',
      agents: [
        { key: 'claude-code', name: 'Claude Code', path: '/claude.json', ok: true },
        { key: 'codex', name: 'Codex', path: '/config.toml', ok: false, error: '写入失败' }
      ]
    })
    const state = await setupView()
    await state.loadList()
    const failed = { agent: 'codex', agentRevision: 'codex-v1', server, replacement: '' } as const
    state.pendingChanges.value = [{ agent: 'claude-code', agentRevision: 'claude-v1', server, replacement: '' }, failed]
    await state.saveList()
    await state.confirmDialog.value.onConfirm()
    expect(state.pendingChanges.value).toEqual([failed])
    expect(state.dirty.value).toBe(true)
    expect(state.loaded.value).toBe(false)
  })

  it('从发现行启停后保留其它草稿，补入新登记的托管项', async () => {
    const updated = listing(true)
    updated.servers[0] = { ...server, agents: [] }
    updated.detected[0] = { ...updated.detected[0]!, enabled: false }
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValueOnce(listing()).mockResolvedValueOnce(updated)
    vi.spyOn(mcpApi, 'toggleMcp').mockResolvedValue({
      success: true,
      revision: 'list-v2',
      agents: [{ key: 'claude-code', name: 'Claude Code', path: '/claude.json', ok: true }]
    })
    const state = await setupView()
    await state.loadList()
    const draft = { ...server, name: 'draft' }
    state.servers.value.push(draft)
    await state.toggleServer(server, 'claude-code', false)
    expect(state.servers.value).toEqual([draft, ...state.baseline.value])
    expect(state.dirty.value).toBe(true)
  })

  it('保存已成功但状态刷新失败时保留提交基线，阻止再次写入', async () => {
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValueOnce(listing()).mockRejectedValueOnce(new Error('刷新失败'))
    const save = vi.spyOn(mcpApi, 'saveMcp').mockResolvedValue({ success: true, revision: 'list-v2', agents: [] })
    const state = await setupView()
    await state.loadList()
    state.servers.value.push({ ...server, agents: [] })
    await state.saveList()
    expect(state.baseline.value).toEqual(state.servers.value)
    expect(state.dirty.value).toBe(false)
    expect(state.loaded.value).toBe(false)
    expect(state.loadError.value).toContain('列表已保存')
    expect(state.saveError.value).toBe('')
    await state.saveList()
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('不同的同名原生配置会阻止跨客户端启用', async () => {
    const result = listing()
    result.detected.push({
      name: 'demo',
      agent: 'codex',
      enabled: true,
      server: { ...server, command: 'different', agents: ['codex'] }
    })
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValue(result)
    const toggle = vi.spyOn(mcpApi, 'toggleMcp')
    const state = await setupView()
    await state.loadList()
    await state.toggleServer(server, 'codex', true)
    expect(toggle).not.toHaveBeenCalled()
    expect(state.saveError.value).toContain('同名配置')
  })

  it('读取失败后禁用写入，保留未保存内容供用户恢复', async () => {
    vi.spyOn(mcpApi, 'getMcp').mockResolvedValueOnce(listing()).mockRejectedValueOnce(new Error('读取失败'))
    const state = await setupView()
    await state.loadList()
    state.servers.value.push({ ...server })
    await state.loadList()
    expect(state.servers.value).toHaveLength(1)
    expect(state.loaded.value).toBe(false)
    expect(state.loadError.value).toBe('读取失败')
  })
})
