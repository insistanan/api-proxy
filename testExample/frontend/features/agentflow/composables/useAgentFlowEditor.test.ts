import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { agentFlowApi } from '@/api/agent-flow'
import { useAgentFlowEditor } from '@/features/agentflow/composables/useAgentFlowEditor'
import { ApiError } from '@/shared/services/http'
import type { AgentFlow } from '@/types/agent-flow'

function saved(name: string, updatedAt: number): AgentFlow {
  return { id: 'flow-a', createdAt: 1, updatedAt, name, nodes: [{ id: 'task', kind: 'task', x: 0, y: 0 }], edges: [] }
}

describe('画布保存结果核对', () => {
  let scope: ReturnType<typeof effectScope>
  beforeEach(() => {
    setActivePinia(createPinia())
    scope = effectScope()
    vi.spyOn(agentFlowApi, 'listAgents').mockResolvedValue([])
  })
  afterEach(() => {
    scope.stop()
    vi.restoreAllMocks()
  })

  it('断线后不重复新建，重读已提交的版本时保留后续编辑', async () => {
    const editor = scope.run(useAgentFlowEditor)!
    const list = vi.spyOn(agentFlowApi, 'listFlows').mockResolvedValue([])
    const create = vi.spyOn(agentFlowApi, 'createFlow').mockRejectedValue(new TypeError('连接中断'))
    await editor.loadAll()
    editor.flowName.value = '第一次提交'
    const submitted = editor.draft()
    const requestId = editor.requestId.value
    expect(await editor.saveCurrentFlow()).toBe(false)
    expect(editor.reloadRequired.value).toBe(true)
    editor.flowName.value = '断线后编辑'
    expect(await editor.saveCurrentFlow()).toBe(false)
    expect(create).toHaveBeenCalledTimes(1)
    expect(create).toHaveBeenCalledWith(submitted, requestId)

    list.mockResolvedValue([{ ...submitted, id: requestId, createdAt: 10, updatedAt: 10 }])
    await editor.loadAll()
    expect(editor.currentFlowId.value).toBe(requestId)
    expect(editor.currentUpdatedAt.value).toBe(10)
    expect(editor.reloadRequired.value).toBe(false)
    expect(editor.flowName.value).toBe('断线后编辑')
    expect(editor.dirty.value).toBe(true)
    editor.flowName.value = '第一次提交'
    expect(editor.dirty.value).toBe(false)
  })

  it.each<[string, AgentFlow]>([
    ['修订未更新', saved('新内容', 1)],
    ['编号不匹配', { ...saved('新内容', 2), id: 'flow-b' }],
    ['画布为空', { ...saved('新内容', 2), nodes: [] }]
  ])('成功响应但%s时保留草稿，重读前禁止重写或删除', async (_reason, response) => {
    const editor = scope.run(useAgentFlowEditor)!
    const list = vi.spyOn(agentFlowApi, 'listFlows').mockResolvedValue([saved('原版', 1)])
    const update = vi.spyOn(agentFlowApi, 'updateFlow').mockResolvedValue(response)
    const remove = vi.spyOn(agentFlowApi, 'deleteFlow').mockResolvedValue(null)
    await editor.loadAll()
    editor.flowName.value = '新内容'
    expect(await editor.saveCurrentFlow()).toBe(false)
    expect(editor.reloadRequired.value).toBe(true)
    expect(editor.dirty.value).toBe(true)
    expect(await editor.saveCurrentFlow()).toBe(false)
    expect(await editor.deleteCurrentFlow()).toBe(false)
    expect(update).toHaveBeenCalledTimes(1)
    expect(remove).not.toHaveBeenCalled()
    list.mockResolvedValue([{ ...saved('新内容', 2), nodes: [] }])
    await editor.loadAll()
    expect(editor.reloadRequired.value).toBe(true)
    expect(editor.nodes.value).toHaveLength(1)
    expect(editor.currentUpdatedAt.value).toBe(1)
    list.mockResolvedValue([saved('新内容', 2)])
    await editor.loadAll()
    expect(editor.currentUpdatedAt.value).toBe(2)
    expect(editor.reloadRequired.value).toBe(false)
    expect(editor.dirty.value).toBe(false)
  })

  it('修订冲突不覆盖本地草稿或冒用新修订，原记录删除后可另存', async () => {
    const editor = scope.run(useAgentFlowEditor)!
    const list = vi.spyOn(agentFlowApi, 'listFlows').mockResolvedValue([saved('原版', 1)])
    const update = vi.spyOn(agentFlowApi, 'updateFlow').mockRejectedValue(new ApiError('修订冲突', 409))
    await editor.loadAll()
    editor.flowName.value = '我的草稿'
    expect(await editor.saveCurrentFlow()).toBe(false)
    list.mockResolvedValue([saved('其他人的修改', 2)])
    await editor.loadAll()
    expect(editor.conflict.value?.updatedAt).toBe(2)
    expect(editor.currentUpdatedAt.value).toBe(1)
    expect(editor.flowName.value).toBe('我的草稿')
    expect(await editor.saveCurrentFlow()).toBe(false)
    expect(update).toHaveBeenCalledTimes(1)

    list.mockResolvedValue([])
    await editor.loadAll()
    expect(editor.currentFlowId.value).toBe('')
    expect(editor.conflict.value).toBeUndefined()
    expect(editor.dirty.value).toBe(true)
    expect(editor.flowName.value).toBe('我的草稿')
  })
})
