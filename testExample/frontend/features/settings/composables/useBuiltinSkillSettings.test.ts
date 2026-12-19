import { describe, expect, it, vi, afterEach } from 'vitest'
import { ref } from 'vue'
import { builtinSkillSettingsApi as api } from '@/api/builtinSkillSettings'
import { settingsApi } from '@/api/settings'
import { useBuiltinSkillSettings } from '@/features/settings/composables/useBuiltinSkillSettings'
import type { BuiltinSkillSettings } from '@/types/builtinSkillSettings'

const defaults = { url: 'http://localhost:3000', hasKey: true, models: [], defaultImageModel: 'gpt-image-2' }

describe('内置技能连接', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('按 Images 建议顺序合并网关模型，刷新建议不覆盖已保存的模型或草稿', async () => {
    vi.spyOn(api, 'defaults').mockResolvedValue({ ...defaults, models: ['local-image', 'gpt-image-2'] })
    vi.spyOn(api, 'get').mockResolvedValue({ local: true, model: 'custom' } as BuiltinSkillSettings)
    const suggestions = vi.spyOn(settingsApi, 'getModelSuggestions').mockResolvedValue([
      { name: 'other', protocols: ['chat'] },
      { name: 'multi', protocols: ['chat', 'images'] },
      { name: 'gpt-image-2', protocols: ['images'] }
    ])
    const editor = useBuiltinSkillSettings('generate-image', ref(false), ref(false))
    await editor.load()
    expect(editor.models.value).toEqual(['multi', 'gpt-image-2', 'local-image'])
    expect(editor.draft.value!.model).toBe('custom')
    expect(editor.dirty.value).toBe(false)

    editor.changeConnection(false, 'https://gateway.example.org')
    expect(editor.draft.value!.model).toBe('gpt-image-2')
    expect(editor.models.value).toEqual(['multi', 'gpt-image-2'])
    vi.spyOn(api, 'check')
      .mockResolvedValueOnce({ models: ['remote-image'] })
      .mockRejectedValueOnce(new Error('连接失败'))
    await editor.check()
    expect(editor.models.value).toEqual(['multi', 'gpt-image-2', 'remote-image'])
    expect(editor.draft.value!.model).toBe('gpt-image-2')
    await editor.check()
    expect(editor.models.value).toEqual(['multi', 'gpt-image-2'])
    expect(editor.notice.value?.type).toBe('error')

    editor.draft.value!.model = 'manual'
    suggestions.mockResolvedValue([{ name: 'new-image', protocols: ['images'] }])
    await editor.load()
    expect(editor.models.value).toEqual(['new-image'])
    expect(editor.draft.value!.model).toBe('manual')
    expect(editor.dirty.value).toBe(true)
  })

  it('建议读取失败时提示错误，仍可编辑图片设置', async () => {
    vi.spyOn(api, 'defaults').mockResolvedValue({ ...defaults, models: ['local-image'] })
    vi.spyOn(api, 'get').mockResolvedValue({ local: true, model: 'gpt-image-2' } as BuiltinSkillSettings)
    vi.spyOn(settingsApi, 'getModelSuggestions').mockRejectedValue(new Error('建议读取失败'))
    const editor = useBuiltinSkillSettings('generate-image', ref(false), ref(false))
    await editor.load()
    expect(editor.suggestionsError.value).toContain('建议读取失败')
    expect(editor.models.value).toEqual(['local-image'])
    expect(editor.draft.value!.model).toBe('gpt-image-2')
  })

  it('换址时清除旧连接的密钥和渠道，恢复本机配置只更新草稿', async () => {
    const saved = {
      local: false,
      url: 'https://old.example.org',
      key: '',
      hasKey: true,
      channels: ['source'],
      searchId: 'source',
      readId: 'source',
      revision: 'initial'
    } as BuiltinSkillSettings
    vi.spyOn(api, 'defaults').mockResolvedValue(defaults)
    vi.spyOn(api, 'get').mockResolvedValue(saved)
    const put = vi.spyOn(api, 'save')
    const check = vi.spyOn(api, 'check')
    const editor = useBuiltinSkillSettings('web-research', ref(false), ref(false))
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
