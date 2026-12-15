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
  const app = createApp({
    setup() {
      state = usePromptChains()
      return () => null
    }
  })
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

describe('提示词链记录与模板', () => {
  const record = {
    id: 'record',
    name: '需求整理',
    updatedAt: 10,
    nodes: [{ id: 'a', title: '', content: '原文', x: 0, y: 0 }],
    edges: []
  }
  const template = {
    ...record,
    id: 'template',
    name: '复盘',
    isTemplate: true,
    nodes: [
      { ...record.nodes[0], width: 480, height: 320 },
      { ...record.nodes[0], id: 'b', x: 600 }
    ],
    edges: [{ source: 'a', target: 'b' }]
  }

  it('编辑模板可恢复草稿，保存只更新原模板，套用时使用新版本', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([template, record])
    vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 11 }))
    const update = vi.spyOn(promptChainsApi, 'update').mockImplementation(async input => ({ ...input, updatedAt: 12 }))
    const { state } = await mount()
    await state.editTemplate(template.id)
    expect(state.current.value).toEqual(template)
    expect(state.dirty.value).toBe(false)
    state.name.value = '我的模板'
    state.nodes.value[0].data.content = '新版'
    state.edges.value = []
    await state.switchTo(record.id)
    const [draft] = state.drafts.value
    expect(draft.chainId).toBe(template.id)
    expect(draft.graph.isTemplate).toBeUndefined()
    expect(state.store.templates[0].nodes[0].content).toBe('原文')
    await state.editTemplate(template.id)
    expect(state.name.value).toBe('我的模板')
    expect(state.edges.value).toEqual([])
    await state.save()
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        id: template.id,
        updatedAt: template.updatedAt,
        isTemplate: true,
        name: '我的模板',
        edges: []
      }),
      { id: draft.id, updatedAt: 11 }
    )
    expect(state.drafts.value).toEqual([])
    expect(state.store.templates).toHaveLength(1)
    expect(state.store.records).toEqual([record])
    await state.applyTemplate(template.id)
    expect(state.current.value).toBeUndefined()
    expect(state.nodes.value[0].data.content).toBe('新版')
    state.nodes.value[0].data.content = '副本'
    expect(state.store.templates[0].nodes[0].content).toBe('新版')
  })

  it('旧链按记录打开，存为模板只复制画布，不提交或清理记录草稿', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([record])
    vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 11 }))
    const create = vi
      .spyOn(promptChainsApi, 'create')
      .mockImplementation(async input => ({ ...input, id: 'new', updatedAt: 12 }))
    const { state } = await mount()
    expect(state.dirty.value).toBe(false)
    state.nodes.value = state.nodes.value.map(node => ({ ...node, width: 450, height: 300 }))
    await state.sync()
    const [draft] = state.drafts.value
    expect(draft.graph.nodes[0]).toMatchObject({ width: 450, height: 300 })
    state.saveAs.value = { kind: 'template', name: '通用流程' }
    await state.save()
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ isTemplate: true, name: '通用流程' }))
    expect(state.store.templates[0].nodes).toEqual(draft.graph.nodes)
    expect(state.current.value).toEqual(record)
    expect(state.dirty.value).toBe(true)
    expect(state.drafts.value).toEqual([draft])
    const update = vi.spyOn(promptChainsApi, 'update').mockImplementation(async input => ({ ...input, updatedAt: 13 }))
    await state.save()
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: record.id }), { id: draft.id, updatedAt: 11 })
    expect(state.drafts.value).toEqual([])
  })

  it('套用模板先保留原草稿，带入尺寸和连线，另建记录且不修改模板', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([template, record])
    const sync = vi
      .spyOn(promptChainsApi, 'saveDraft')
      .mockImplementation(async input => ({ id: input.id, updatedAt: 11 }))
    const create = vi
      .spyOn(promptChainsApi, 'create')
      .mockImplementation(async input => ({ ...input, id: 'new', updatedAt: 12 }))
    const { state } = await mount()
    expect(state.current.value).toEqual(record)
    state.nodes.value[0].data.content = '编辑中'
    await state.applyTemplate(template.id)
    expect(sync.mock.calls[0][0].chainId).toBe(record.id)
    expect(state.current.value).toBeUndefined()
    expect(state.pending.value).toBe(true)
    expect(state.nodes.value[0]).toMatchObject({ width: 480, height: 320 })
    state.nodes.value[0].data.content = '新内容'
    await state.save()
    const [input, draft] = create.mock.calls[0]
    expect(draft).toBeUndefined()
    expect(input.isTemplate).toBeUndefined()
    expect(input.nodes[0]).toMatchObject({ content: '新内容', width: 480, height: 320 })
    expect(input.edges).toEqual(template.edges)
    expect(state.store.templates[0].nodes[0].content).toBe('原文')
    expect(state.store.records.map(item => item.id)).toEqual(['new', record.id])
    expect(state.drafts.value[0].graph.nodes[0].content).toBe('编辑中')
  })

  it('确认删除套用模板生成的记录时只删除当前副本', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([template])
    vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 11 }))
    const remove = vi.spyOn(promptChainsApi, 'remove').mockResolvedValue(null)
    const discard = vi.spyOn(promptChainsApi, 'discardDraft').mockResolvedValue(null)
    const { state } = await mount()
    await state.applyTemplate(template.id)
    await state.sync()
    const [draft] = state.drafts.value
    state.remove()
    expect(state.dialog.value).toMatchObject({ modelValue: true, confirmText: '删除记录' })
    expect(discard).not.toHaveBeenCalled()
    await state.dialog.value.onConfirm()
    expect(discard).toHaveBeenCalledWith({ id: draft.id, updatedAt: 11 })
    expect(remove).not.toHaveBeenCalled()
    expect(state.store.templates).toEqual([template])
    expect(state.drafts.value).toEqual([])
    expect(state.hasDraft.value).toBe(false)
  })

  it('删除已保存记录时一并提交草稿修订，失败后保留画布和记录', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([record])
    vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(async input => ({ id: input.id, updatedAt: 11 }))
    const remove = vi
      .spyOn(promptChainsApi, 'remove')
      .mockRejectedValueOnce(new ApiError('记录已更改', 409))
      .mockResolvedValue(null)
    const { state } = await mount()
    state.name.value = '修改中'
    await state.sync()
    const [draft] = state.drafts.value
    state.remove()
    await state.dialog.value.onConfirm()
    expect(remove).toHaveBeenCalledWith(record, { id: draft.id, updatedAt: 11 })
    expect(state.error.value).toContain('记录已更改')
    expect(state.name.value).toBe('修改中')
    expect(state.store.records).toEqual([record])
    expect(state.drafts.value).toEqual([draft])
    state.remove()
    await state.dialog.value.onConfirm()
    expect(state.store.records).toEqual([])
    expect(state.drafts.value).toEqual([])
  })

  it('草稿同步失败时不切走画布', async () => {
    vi.mocked(promptChainsApi.list).mockResolvedValue([template])
    vi.spyOn(promptChainsApi, 'saveDraft').mockRejectedValue(new TypeError('网络中断'))
    const { state } = await mount()
    expect(state.current.value).toBeUndefined()
    state.name.value = '未同步'
    await state.applyTemplate(template.id)
    expect(state.name.value).toBe('未同步')
    expect(state.syncError.value).toContain('网络中断')
    expect(state.pending.value).toBe(true)
  })
})

describe('提示词链草稿', () => {
  it('仅修改正文也会定时保存，不重复上传未变化的草稿，不更新正式记录', async () => {
    const save = vi
      .spyOn(promptChainsApi, 'saveDraft')
      .mockImplementation(async input => ({ id: input.id, updatedAt: 1 }))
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
    const save = vi
      .spyOn(promptChainsApi, 'saveDraft')
      .mockImplementation(async input => ({ id: input.id, updatedAt: input.updatedAt + 1 }))
    const { state } = await mount()
    state.name.value = '编辑中'
    await vi.advanceTimersByTimeAsync(3000)
    const [saved] = state.drafts.value
    vi.mocked(promptChainsApi.listDrafts).mockResolvedValue([saved])
    const target = { ...emptyCard(412, 97), width: 520 }
    state.nodes.value.push(target)
    state.edges.value.push(link({ source: state.nodes.value[0].id, target: target.id }))
    const { state: restored } = await refresh()
    expect(restored.nodes.value[1]).toMatchObject({
      position: { x: 412, y: 97 },
      width: target.width,
      height: target.height
    })
    expect(restored.edges.value[0].target).toBe(target.id)
    expect(restored.pending.value).toBe(true)
    await vi.advanceTimersByTimeAsync(3000)
    expect(save.mock.calls[1][0]).toMatchObject({ id: saved.id, updatedAt: 1 })
    expect(restored.pending.value).toBe(false)
  })

  it('提交前等旧写入完成，用最新内容和已确认的草稿修订一次提交', async () => {
    let resolve!: (ref: ChainDraftRef) => void
    const save = vi.spyOn(promptChainsApi, 'saveDraft').mockImplementation(
      () =>
        new Promise(done => {
          resolve = done
        })
    )
    const create = vi
      .spyOn(promptChainsApi, 'create')
      .mockImplementation(async input => ({ ...input, id: 'saved', updatedAt: 10 }))
    const { state } = await mount()
    state.name.value = '记录'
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

  it('切换记录前同步空白草稿，离开编辑器后注销也会清理本地副本', async () => {
    const save = vi
      .spyOn(promptChainsApi, 'saveDraft')
      .mockImplementation(async input => ({ id: input.id, updatedAt: 1 }))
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
    const save = vi
      .spyOn(promptChainsApi, 'saveDraft')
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
    const save = vi
      .spyOn(promptChainsApi, 'saveDraft')
      .mockRejectedValueOnce(new ApiError('修订冲突', 409))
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
