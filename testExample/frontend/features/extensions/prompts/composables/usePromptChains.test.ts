// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, markRaw, toRaw } from 'vue'
import { createPinia } from 'pinia'
import { promptChainsApi } from '@/api/prompts'
import { usePromptChains } from '@/features/extensions/prompts/composables/usePromptChains'
import { emptyCard, link } from '@/features/extensions/prompts/utils/promptChain'
import { ApiError } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { ChainDraftRef } from '@/types/prompt-library'

const cleanups: (() => void)[] = []
beforeEach(() => {
  vi.useFakeTimers()
  vi.spyOn(promptChainsApi, 'list').mockResolvedValue([])
  vi.spyOn(promptChainsApi, 'listDrafts').mockResolvedValue([])
})
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  sessionStorage.clear()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

async function mount() {
  const pinia = createPinia()
  let state!: ReturnType<typeof usePromptChains>
  const app = createApp({ setup() { state = usePromptChains(); return () => null } })
  app.use(pinia)
  app.mount(document.createElement('div'))
  cleanups.push(() => app.unmount())
  await vi.advanceTimersByTimeAsync(0)
  expect(state.loadError.value).toBe('')
  return { state, auth: useAuthStore(pinia) }
}

function refresh() {
  window.dispatchEvent(new Event('pagehide'))
  cleanups.pop()!()
  return mount()
}

describe('提示词链草稿', () => {
  it('仅修改正文也会定时保存，不重复上传未变化的草稿，不更新正式模板', async () => {
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 1 }))
    const { state } = await mount()
    state.nodes.value = state.nodes.value.map(node => markRaw(toRaw(node)))
    await vi.advanceTimersByTimeAsync(3000)
    expect(save).not.toHaveBeenCalled()
    state.nodes.value[0].data.content = '只写正文'
    await vi.advanceTimersByTimeAsync(6000)
    expect(save).toHaveBeenCalledTimes(1)
    expect(save.mock.calls[0][0].graph.nodes[0].content).toBe('只写正文')
    expect(state.pending.value).toBe(false)
    expect(state.dirty.value).toBe(true)
    expect(state.store.entries).toEqual([])
  })

  it('刷新优先恢复未同步的节点和连线，再从原草稿修订续写', async () => {
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: input.updatedAt + 1 }))
    const { state } = await mount()
    state.name.value = '编辑中'
    await vi.advanceTimersByTimeAsync(3000)
    const [saved] = state.drafts.value
    vi.mocked(promptChainsApi.listDrafts).mockResolvedValue([saved])
    const target = emptyCard(412, 97)
    state.nodes.value.push(target)
    state.edges.value.push(link({ source: state.nodes.value[0].id, target: target.id }))
    const { state: restored } = await refresh()
    expect(restored.nodes.value[1].position).toEqual({ x: 412, y: 97 })
    expect(restored.edges.value[0].target).toBe(target.id)
    expect(restored.pending.value).toBe(true)
    await vi.advanceTimersByTimeAsync(3000)
    expect(save.mock.calls[1][0]).toMatchObject({ id: saved.id, updatedAt: 1 })
    expect(restored.pending.value).toBe(false)
  })

  it('提交前等旧写入完成，用最新内容和已确认的草稿修订一次提交', async () => {
    let resolve!: (ref: ChainDraftRef) => void
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(() => new Promise(done => { resolve = done }))
    const create = vi.spyOn(promptChainsApi, 'create').mockImplementation(async input => ({ ...input, id: 'saved', updatedAt: 10 }))
    const { state } = await mount()
    state.name.value = '模板'
    await vi.advanceTimersByTimeAsync(3000)
    state.nodes.value[0].data.content = '最新内容'
    const submission = state.save()
    expect(create).not.toHaveBeenCalled()
    const revision = { id: save.mock.calls[0][0].id, updatedAt: 9 }
    resolve(revision)
    await submission
    expect(create.mock.calls[0][0].nodes[0].content).toBe('最新内容')
    expect(create.mock.calls[0][1]).toEqual(revision)
    expect(state.hasDraft.value).toBe(false)
    expect(state.drafts.value).toEqual([])
  })

  it('切换模板前同步空白草稿，离开编辑器后注销也会清理本地副本', async () => {
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 1 }))
    const { state, auth } = await mount()
    state.nodes.value.push(emptyCard(40, 50))
    await state.switchTo()
    expect(save.mock.calls[0][0].graph.nodes).toHaveLength(2)
    expect(state.nodes.value).toHaveLength(1)
    await state.switchTo(`draft:${state.drafts.value[0].id}`)
    expect(state.nodes.value).toHaveLength(2)
    expect(state.pending.value).toBe(false)
    state.name.value = '未同步的修改'
    await vi.advanceTimersByTimeAsync(300)
    cleanups.pop()!()
    expect(sessionStorage.length).toBe(1)
    auth.clearAuth()
    expect(sessionStorage.length).toBe(0)
  })

  it('网络恢复后续存，校验失败时等内容修改后再试', async () => {
    const save = vi.spyOn(promptChainsApi, 'saveDraft')
      .mockRejectedValueOnce(new TypeError('网络中断'))
      .mockRejectedValueOnce(new ApiError('内容超限', 400))
      .mockImplementation(async input => ({ id: input.id, updatedAt: 3 }))
    const { state } = await mount()
    state.name.value = '待保存'
    await vi.advanceTimersByTimeAsync(3000)
    expect(state.syncError.value).toContain('网络中断')
    await vi.advanceTimersByTimeAsync(30_000)
    expect(save).toHaveBeenCalledTimes(2)
    expect(state.syncError.value).toContain('内容超限')
    state.name.value = '修改后'
    await vi.advanceTimersByTimeAsync(3000)
    expect(state.syncError.value).toBe('')
    expect(state.pending.value).toBe(false)
  })

  it('草稿冲突后独立保存，注销时清理当前页副本', async () => {
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockRejectedValueOnce(new ApiError('修订冲突', 409))
      .mockImplementation(async input => ({ id: input.id, updatedAt: 2 }))
    const { state, auth } = await mount()
    state.name.value = '本页修改'
    await vi.advanceTimersByTimeAsync(6000)
    expect(save.mock.calls[1][0].id).not.toBe(save.mock.calls[0][0].id)
    expect(save.mock.calls[1][0].graph.name).toBe('本页修改')
    state.name.value = '待同步'
    await vi.advanceTimersByTimeAsync(300)
    auth.clearAuth()
    expect(sessionStorage.length).toBe(0)
    expect(state.drafts.value).toEqual([])
  })
})
