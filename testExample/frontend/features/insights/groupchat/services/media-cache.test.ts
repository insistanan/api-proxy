import { afterEach, describe, expect, it, vi } from 'vitest'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { loadMediaUrl } from '@/features/insights/groupchat/services/media-cache'

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })
describe('群聊图片缓存', () => {
  it('同一 ID 在同一认证会话内只请求一次，失败不缓存，认证会话变化后重新请求', async () => {
    let counter = 0
    vi.stubGlobal('URL', { createObjectURL: () => `blob:${++counter}`, revokeObjectURL: vi.fn() })
    const media = vi.spyOn(groupchat, 'media')
      .mockRejectedValueOnce(new Error('失败'))
      .mockResolvedValue({ blob: async () => new Blob(['x']) } as Response)
    await expect(loadMediaUrl('a', 10)).rejects.toThrow('失败')
    const first = await loadMediaUrl('a', 10)
    expect(await loadMediaUrl('a', 10)).toBe(first)
    expect(media).toHaveBeenCalledTimes(2)
    await loadMediaUrl('a', 11)
    expect(media).toHaveBeenCalledTimes(3)
  })
})
