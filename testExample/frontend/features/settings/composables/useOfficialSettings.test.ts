import { describe, expect, it, vi, afterEach } from 'vitest'
import { ref } from 'vue'
import { officialSettingsApi as api } from '@/api/officialSettings'
import { useOfficialSettings } from '@/features/settings/composables/useOfficialSettings'
import type { OfficialSettings } from '@/types/officialSettings'

describe('官方技能连接', () => {
  afterEach(() => { vi.restoreAllMocks() })

  it('换址时清除旧连接的密钥和渠道，恢复本机配置只更新草稿', async () => {
    const saved = {
      local: false, url: 'https://old.example.org', key: '', hasKey: true, channels: ['source'],
      searchId: 'source', readId: 'source', revision: 'initial'
    } as OfficialSettings
    vi.spyOn(api, 'defaults').mockResolvedValue({ url: 'http://localhost:3000', hasKey: true, models: [] })
    vi.spyOn(api, 'get').mockResolvedValue(saved)
    const put = vi.spyOn(api, 'save')
    const check = vi.spyOn(api, 'check')
    const editor = useOfficialSettings('web-research', ref(false), ref(false))
    await editor.load()
    expect(check).not.toHaveBeenCalled()
    editor.draft.value!.key = 'test-only'
    editor.changeConnection(false, 'https://new.example.org')
    expect(editor.draft.value).toMatchObject({ key: '', hasKey: false, searchId: '', readId: '', channels: [] })
    editor.changeConnection(true)
    expect(editor.draft.value).toMatchObject({ url: 'http://localhost:3000', local: true, key: '', hasKey: true })
    expect(editor.dirty.value).toBe(true)
    expect(put).not.toHaveBeenCalled()
  })
})
