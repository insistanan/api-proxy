// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { usePromptLibrary } from '@/features/extensions/prompts/composables/usePromptLibrary'
import { useAuthStore } from '@/shared/stores/auth'
import { promptsApi } from '@/api/prompts'
import type { PromptSnippet } from '@/types/prompt-library'

const cleanups: (() => void)[] = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
})
async function setup() {
  const pinia = createPinia(),
    host = document.createElement('div')
  let state!: ReturnType<typeof usePromptLibrary>
  const app = createApp({
    setup() {
      state = usePromptLibrary()
      return () => null
    }
  })
  app.use(pinia)
  app.mount(host)
  cleanups.push(() => app.unmount())
  await new Promise(resolve => setTimeout(resolve, 0))
  return { state, auth: useAuthStore(pinia) }
}
const base = { content: '正文', tags: ['Go'], pinned: false, createdAt: 1, updatedAt: 1 }

describe('提示词库列表状态', () => {
  it('置顶优先、按更新时间排序，支持搜索正文和标签以及标签筛选', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue([
      { ...base, id: '1', title: '最早', pinned: true },
      { ...base, id: '2', title: '最新', updatedAt: 9, tags: ['Vue'], content: '前端正文' },
      { ...base, id: '3', title: '其他', updatedAt: 4 }
    ])
    const { state } = await setup()
    expect(state.filtered.value.map(item => item.id)).toEqual(['1', '2', '3'])
    state.search.value = '前端'
    expect(state.filtered.value.map(item => item.id)).toEqual(['2'])
    state.search.value = 'go'
    expect(state.filtered.value).toHaveLength(2)
    state.tag.value = 'Vue'
    expect(state.filtered.value).toHaveLength(0)
    state.search.value = ''
    state.selectVisible()
    expect(state.selected.value.map(item => item.id)).toEqual(['2'])
  })
  it('多条置顶共存，全部排在未标记条目之前且保持更新时间倒序', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue([
      { ...base, id: '1', title: '置顶旧', pinned: true, updatedAt: 2 },
      { ...base, id: '2', title: '置顶新', pinned: true, updatedAt: 8 },
      { ...base, id: '3', title: '普通', updatedAt: 9 }
    ])
    const { state } = await setup()
    expect(state.filtered.value.map(item => item.title)).toEqual(['置顶新', '置顶旧', '普通'])
  })
  it('认证代次变化时同步清理已提交列表', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue([{ ...base, id: '1', title: '私有提示词' }])
    const { state, auth } = await setup()
    expect(state.store.entries).toHaveLength(1)
    auth.setApiKey('another-key')
    expect(state.store.entries).toHaveLength(0)
  })
  it('重新加载取消前一请求且迟到结果不能覆盖新列表', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValueOnce([])
    const { state } = await setup()
    let resolveOld!: (entries: PromptSnippet[]) => void
    const list = vi
      .spyOn(promptsApi, 'list')
      .mockImplementationOnce(
        () =>
          new Promise(resolve => {
            resolveOld = resolve
          })
      )
      .mockResolvedValueOnce([{ ...base, id: 'new', title: '新列表' }])
    const old = state.load()
    const signal = list.mock.calls[0][0]!
    await state.load()
    expect(signal.aborted).toBe(true)
    resolveOld([{ ...base, id: 'old', title: '旧列表' }])
    await old
    expect(state.store.entries.map(item => item.id)).toEqual(['new'])
    expect(state.loading.value).toBe(false)
  })
  it('旧请求失败不能清除新请求的加载状态或覆盖错误', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValueOnce([])
    const { state } = await setup()
    let rejectOld!: (error: Error) => void
    let rejectNew!: (error: Error) => void
    vi.spyOn(promptsApi, 'list')
      .mockImplementationOnce(
        () =>
          new Promise((_, reject) => {
            rejectOld = reject
          })
      )
      .mockImplementationOnce(
        () =>
          new Promise((_, reject) => {
            rejectNew = reject
          })
      )
    const old = state.load(),
      current = state.load()
    rejectOld(new Error('旧错误'))
    await old
    expect(state.loading.value).toBe(true)
    expect(state.error.value).toBe('')
    rejectNew(new Error('新错误'))
    await current
    expect(state.loading.value).toBe(false)
    expect(state.error.value).toBe('新错误')
  })
  it('更新失败时保留已提交状态', async () => {
    const entry = { ...base, id: '1', title: '条目' }
    vi.spyOn(promptsApi, 'list').mockResolvedValue([entry])
    vi.spyOn(promptsApi, 'update').mockRejectedValue(new Error('冲突'))
    const { state } = await setup()
    await state.togglePin(entry)
    expect(state.store.entries[0].pinned).toBe(false)
    expect(state.busy.value).toBe(false)
  })
  it('批量替换标签后更新成功项并清除已完成选择', async () => {
    const entries = [
      { ...base, id: '1', title: '第一条' },
      { ...base, id: '2', title: '第二条', tags: ['旧标签'] }
    ]
    vi.spyOn(promptsApi, 'list').mockResolvedValue(entries)
    const update = vi
      .spyOn(promptsApi, 'update')
      .mockImplementation(async entry => ({ ...entry, updatedAt: entry.updatedAt + 1 }))
    const { state } = await setup()
    state.selection.value = ['1', '2']
    expect(await state.updateTags(state.selected.value, ['新标签', 'Go'])).toBe(true)
    expect(update).toHaveBeenCalledTimes(2)
    expect(state.store.entries.map(item => item.tags)).toEqual([
      ['新标签', 'Go'],
      ['新标签', 'Go']
    ])
    expect(state.selection.value).toEqual([])
  })
  it('批量操作遇到单条失败时继续处理，并保留失败项供重试', async () => {
    const entries = [
      { ...base, id: '1', title: '失败项' },
      { ...base, id: '2', title: '成功项' }
    ]
    vi.spyOn(promptsApi, 'list').mockResolvedValue(entries)
    vi.spyOn(promptsApi, 'remove').mockRejectedValueOnce(new Error('修订冲突')).mockResolvedValueOnce(null)
    const { state } = await setup()
    state.selection.value = ['1', '2']
    await state.removeMany(state.selected.value)
    expect(state.store.entries.map(item => item.id)).toEqual(['1'])
    expect(state.selection.value).toEqual(['1'])
  })
  it('批量改标签遇到修订冲突时仅保留失败项并展示原因', async () => {
    const entries = [
      { ...base, id: '1', title: '冲突项' },
      { ...base, id: '2', title: '成功项' }
    ]
    vi.spyOn(promptsApi, 'list').mockResolvedValue(entries)
    vi.spyOn(promptsApi, 'update')
      .mockRejectedValueOnce(new Error('修订冲突'))
      .mockImplementationOnce(async value => ({ ...value, updatedAt: value.updatedAt + 1 }))
    const { state } = await setup()
    state.selection.value = ['1', '2']
    expect(await state.updateTags(state.selected.value, ['新标签'])).toBe(false)
    expect(state.store.entries.find(item => item.id === '2')?.tags).toEqual(['新标签'])
    expect(state.selection.value).toEqual(['1'])
    expect(state.batchError.value).toContain('冲突项：修订冲突')
  })
})
