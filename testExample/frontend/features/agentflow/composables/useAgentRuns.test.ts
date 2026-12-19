import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { agentFlowApi } from '@/api/agent-flow'
import { useAgentRuns } from '@/features/agentflow/composables/useAgentRuns'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { AgentCatalogStreamMessage, AgentRun, AgentRunStreamMessage } from '@/types/agent-flow'

function run(id: string, updatedAt: number): AgentRun {
  return {
    id,
    updatedAt,
    createdAt: 1,
    title: id,
    status: 'running',
    source: 'web',
    client: 'example',
    eventCount: 0,
    thinkingLevel: 'high',
    graph: { name: id, nodes: [], edges: [] }
  }
}

function untilAbort(signal: AbortSignal) {
  return new Promise<void>(resolve => signal.addEventListener('abort', () => resolve(), { once: true }))
}

describe('运行目录与详情同步', () => {
  let scope: ReturnType<typeof effectScope>
  let catalog: (message: AgentCatalogStreamMessage) => void
  beforeEach(() => {
    setActivePinia(createPinia())
    scope = effectScope()
    vi.spyOn(agentFlowApi, 'streamCatalog').mockImplementation((receive, signal) => {
      catalog = receive
      return untilAbort(signal)
    })
  })
  afterEach(() => {
    scope.stop()
    vi.restoreAllMocks()
  })

  it('迟到的目录快照不丢失新运行或回退修订，删除和认证切换后忽略旧消息', () => {
    const streams = new Map<string, (message: AgentRunStreamMessage) => void>()
    vi.spyOn(agentFlowApi, 'streamRun').mockImplementation((id, receive, signal) => {
      streams.set(id, receive)
      return untilAbort(signal)
    })
    const state = scope.run(useAgentRuns)!
    state.startCatalogStream()
    state.upsert(run('new', 5))
    const detail = streams.get('new')!
    detail({ kind: 'state', run: run('new', 6) })
    catalog({ kind: 'catalog_snapshot', runs: [run('other', 2)] })
    expect(state.activeRun.value?.updatedAt).toBe(6)
    catalog({ kind: 'catalog_snapshot', runs: [run('other', 3), run('new', 4)] })
    expect(state.activeRun.value?.updatedAt).toBe(6)
    detail({ kind: 'run_deleted', runId: 'new' })
    catalog({ kind: 'run_upsert', run: run('new', 7) })
    expect(state.upsert(run('new', 8))).toBe(false)
    expect(state.selectedRunId.value).toBe('other')
    useAuthStore().generation++
    catalog({ kind: 'run_upsert', run: run('old', 9) })
    expect(state.runs.value).toEqual([])
    expect(state.selectedRunId.value).toBe('')
  })

  it('详情 404 后丢弃已删除运行，继续订阅下一条', async () => {
    const stream = vi.spyOn(agentFlowApi, 'streamRun').mockImplementation((_id, _receive, signal) => untilAbort(signal))
    stream.mockRejectedValueOnce(new ApiError('已删除', 404))
    const state = scope.run(useAgentRuns)!
    state.startCatalogStream()
    catalog({ kind: 'catalog_snapshot', runs: [run('removed', 4), run('next', 3)] })
    await Promise.resolve()
    expect(state.selectedRunId.value).toBe('next')
    expect(state.runs.value.map(item => item.id)).toEqual(['next'])
    expect(stream).toHaveBeenCalledTimes(2)
  })
})
