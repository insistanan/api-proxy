import { afterEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, type Ref, type SetupContext } from 'vue'
import { renderToString } from '@vue/server-renderer'
import { api } from '@/api'
import type { DetectedMcpServer, McpAgentKey, McpListResponse } from '@/types'
import McpView from '@/features/extensions/mcp/views/McpView.vue'

vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ generation: 0 }) }))

type State = {
  loadList: () => Promise<void>
  grouped: Ref<Map<McpAgentKey, DetectedMcpServer[]>>
  agents: Ref<McpListResponse['agents']>
  error: Ref<string>
}

async function setupView() {
  let state!: State
  const setup = (McpView as unknown as { setup: (props: object, context: SetupContext) => State }).setup
  await renderToString(createSSRApp({
    setup(props, context) {
      state = setup(props, context)
      return () => null
    }
  }))
  return state
}

afterEach(() => vi.restoreAllMocks())

describe('MCP 只读发现', () => {
  it('分别显示各客户端的同名条目，读取失败时不保留旧结果', async () => {
    const result: McpListResponse = {
      agents: [],
      detected: [
        { name: 'demo', agent: 'codex', enabled: true },
        { name: 'demo', agent: 'claude-code', enabled: false }
      ]
    }
    const load = vi.spyOn(api, 'getMcp').mockResolvedValueOnce(result).mockRejectedValueOnce(new Error('读取失败'))
    const state = await setupView()
    await state.loadList()
    expect(state.grouped.value.get('codex')).toEqual([result.detected[0]])
    expect(state.grouped.value.get('claude-code')).toEqual([result.detected[1]])
    await state.loadList()
    expect(state.grouped.value.size).toBe(0)
    expect(state.error.value).toBe('读取失败')
    expect(load).toHaveBeenCalledTimes(2)
  })
})
