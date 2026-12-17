// @vitest-environment jsdom
import { createApp, defineComponent } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { memoApi } from '@/api/memo'
import { useMemo } from '@/features/memo/composables/useMemo'
import { useMemoStore } from '@/features/memo/stores/memo'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError } from '@/shared/services/http'
import type { MemoEntry } from '@/types/memo'

const toastSpy = vi.fn()
vi.mock('@/shared/composables/useToast', () => ({
  useToast: () => ({ showToast: toastSpy })
}))

function makeMemo(id: string, status: MemoEntry['status'] = 'pending'): MemoEntry {
  return {
    id,
    kind: 'todo',
    title: `title-${id}`,
    category: 'work',
    content: 'body',
    status,
    revision: 'rev-1',
    createdAt: 1000,
    updatedAt: 1000,
    attachments: []
  }
}

const cleanups: Array<() => void> = []

beforeEach(() => {
  setActivePinia(createPinia())
  toastSpy.mockReset()
})

afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
})

function mountMemoComposable() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.setApiKey('test-key')
  auth.confirmAuthentication(auth.generation)

  let api!: ReturnType<typeof useMemo>
  const Host = defineComponent({
    setup() {
      api = useMemo()
      return () => null
    }
  })
  const root = document.createElement('div')
  document.body.append(root)
  const app = createApp(Host)
  app.use(pinia)
  app.mount(root)
  cleanups.push(() => {
    app.unmount()
    root.remove()
  })
  return { api, store: useMemoStore() }
}

describe('useMemo 删除与状态更新提交边界', () => {
  it('删除返回 committed 附件收尾失败时立即移除卡片并重读且保留告警', async () => {
    const entryA = makeMemo('a')
    const entryB = makeMemo('b')
    vi.spyOn(memoApi, 'list').mockResolvedValueOnce([entryA, entryB]).mockResolvedValueOnce([entryB])
    vi.spyOn(memoApi, 'remove').mockRejectedValueOnce(
      new ApiError('卡片已删除，但移动附件目录失败', 500, undefined, 'COMMITTED', true)
    )

    const { api, store } = mountMemoComposable()
    await vi.waitFor(() => expect(store.entries).toHaveLength(2))

    await api.remove(entryA)

    expect(store.entries.map(item => item.id)).toEqual(['b'])
    expect(api.reloadRequired.value).toBe(false)
    expect(api.error.value).toContain('移动附件目录失败')
  })

  it('删除未提交（如修订冲突）时保留原卡片供用户处理', async () => {
    const entryA = makeMemo('a')
    vi.spyOn(memoApi, 'list').mockResolvedValueOnce([entryA])
    vi.spyOn(memoApi, 'remove').mockRejectedValueOnce(new ApiError('记录已被其他窗口修改', 409))

    const { api, store } = mountMemoComposable()
    await vi.waitFor(() => expect(store.entries).toHaveLength(1))

    await api.remove(entryA)

    expect(store.entries.map(item => item.id)).toEqual(['a'])
    expect(api.reloadRequired.value).toBe(false)
    expect(api.error.value).toContain('记录已被其他窗口修改')
  })

  it('删除已提交但后续重读列表失败时仍移除卡片并提示手动刷新', async () => {
    const entryA = makeMemo('a')
    vi.spyOn(memoApi, 'list').mockResolvedValueOnce([entryA]).mockRejectedValueOnce(new Error('network down'))
    vi.spyOn(memoApi, 'remove').mockRejectedValueOnce(
      new ApiError('卡片已删除，但移动附件目录失败', 500, undefined, 'COMMITTED', true)
    )

    const { api, store } = mountMemoComposable()
    await vi.waitFor(() => expect(store.entries).toHaveLength(1))

    await api.remove(entryA)

    expect(store.entries).toHaveLength(0)
    expect(api.error.value).toContain('移动附件目录失败')
    expect(api.error.value).toContain('重新读取列表失败')
    expect(api.reloadRequired.value).toBe(true)
    await api.remove(entryA)
    expect(memoApi.remove).toHaveBeenCalledTimes(1)
    vi.mocked(memoApi.list).mockResolvedValueOnce([])
    await api.load()
    expect(api.reloadRequired.value).toBe(false)
  })
})
