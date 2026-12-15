import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/shared/stores/auth'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { loadMediaUrl } from '@/features/insights/groupchat/services/media-cache'

beforeEach(() => {
  setActivePinia(createPinia())
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
describe('群聊图片缓存', () => {
  it('同一 ID 在同一认证会话内只请求一次，失败不缓存，认证会话变化后重新请求', async () => {
    let counter = 0
    vi.stubGlobal('URL', { createObjectURL: () => `blob:${++counter}`, revokeObjectURL: vi.fn() })
    const auth = useAuthStore()
    const generation = auth.generation
    const media = vi
      .spyOn(groupchat, 'media')
      .mockRejectedValueOnce(new Error('失败'))
      .mockResolvedValue(new Blob(['x']))
    await expect(loadMediaUrl('a', generation)).rejects.toThrow('失败')
    const first = await loadMediaUrl('a', generation)
    expect(await loadMediaUrl('a', generation)).toBe(first)
    expect(media).toHaveBeenCalledTimes(2)
    auth.setApiKey('new')
    await loadMediaUrl('a', auth.generation)
    expect(media).toHaveBeenCalledTimes(3)
  })

  it('认证取消立即撤销已完成的图片缓存', async () => {
    const revoke = vi.fn()
    vi.stubGlobal('URL', { createObjectURL: () => 'blob:complete', revokeObjectURL: revoke })
    vi.spyOn(groupchat, 'media').mockResolvedValue(new Blob(['x']))
    const auth = useAuthStore()
    await loadMediaUrl('complete', auth.generation)
    auth.setApiKey('next')
    await Promise.resolve()
    expect(revoke).toHaveBeenCalledWith('blob:complete')
  })

  it('认证取消后不为迟到的图片正文创建 URL', async () => {
    const create = vi.fn()
    vi.stubGlobal('URL', { createObjectURL: create, revokeObjectURL: vi.fn() })
    let finish!: (value: Blob) => void
    vi.spyOn(groupchat, 'media').mockImplementation(
      () =>
        new Promise(resolve => {
          finish = resolve
        })
    )
    const auth = useAuthStore()
    const pending = loadMediaUrl('late', auth.generation)
    const rejected = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    auth.setApiKey('next')
    finish(new Blob(['old-session']))
    await rejected
    expect(create).not.toHaveBeenCalled()
  })
})
