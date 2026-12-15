import { describe, expect, it, vi, afterEach } from 'vitest'
import { ref } from 'vue'
import { searchApi } from '@/api/search'
import { ApiError } from '@/shared/services/http'
import { useSearchSettings } from '@/features/settings/composables/useSearchSettings'
import { newSearchChannel, providerFields } from '@/features/channels/utils/searchProviders'
import type { SearchConfig } from '@/types/search'

function fixture(): SearchConfig {
  const base = newSearchChannel()
  return {
    revision: '123',
    defaultReadId: 'read',
    defaultSearchId: 'web',
    maxResults: 20,
    maxChars: 50000,
    timeoutSeconds: 45,
    channels: [
      { ...base, id: 'read', name: 'A' },
      { ...base, ...providerFields('brave'), id: 'web', name: 'B' },
      { ...base, id: 'disabled', name: 'C', enabled: false }
    ]
  }
}

describe('联网搜索设置', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('搜索与读取分别过滤停用和不支持的渠道', async () => {
    vi.spyOn(searchApi, 'getConfig').mockResolvedValue(fixture())
    const editor = useSearchSettings(ref(false), ref(false))
    await editor.load()
    expect(editor.choices('read').map(item => item.value)).toEqual(['', 'read'])
    expect(editor.choices('search').map(item => item.value)).toEqual(['', 'read', 'web'])
  })

  it('服务端拒绝旧修订后保留用户修改，切换分类不覆盖草稿', async () => {
    const initial = fixture()
    const get = vi.spyOn(searchApi, 'getConfig').mockResolvedValue(initial)
    const put = vi.spyOn(searchApi, 'saveConfig').mockRejectedValue(new ApiError('配置已更新', 409))
    const editor = useSearchSettings(ref(false), ref(false))
    await editor.load()
    editor.draft.value!.defaultReadId = ''
    await editor.save()
    expect(put).toHaveBeenCalledWith({ ...initial, defaultReadId: '' })
    expect(editor.notice.value?.type).toBe('error')
    await editor.load()
    expect(get).toHaveBeenCalledTimes(1)
    expect(editor.draft.value!.defaultReadId).toBe('')
    expect(editor.dirty.value).toBe(true)
  })
})
