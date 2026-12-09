import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useChannelStore } from '@/features/channels/stores/channel'
import { useRoutingModes } from '@/features/channels/composables/useRoutingModes'
import { usePreferencesStore } from '@/shared/stores/preferences'
import { settingsApi } from '@/api/settings'

vi.mock('vue-router', () => ({ useRouter: () => ({ currentRoute: { value: { params: { type: 'gemini' } } } }) }))

beforeEach(() => setActivePinia(createPinia()))
afterEach(() => vi.restoreAllMocks())

describe('Gemini 客户端伪装快捷入口', () => {
  it('显示 Antigravity 身份并按 Gemini 协议保存切换', async () => {
    const store = useChannelStore()
    store.activeTab = 'gemini'
    const preferences = usePreferencesStore()
    preferences.setClientDisguise('gemini', 'antigravity')
    const save = vi.spyOn(settingsApi, 'setClientDisguise').mockResolvedValue(undefined)
    const modes = useRoutingModes(vi.fn())
    expect(modes.disguiseProtocol.value).toBe('gemini')
    expect(modes.disguiseLabel.value).toBe('Antigravity 伪装')
    await modes.setClientDisguiseIdentity('off')
    expect(save).toHaveBeenCalledWith('gemini', 'off')
    expect(preferences.clientDisguiseByProtocol.gemini).toBe('off')
  })

  it('保存失败保留原身份', async () => {
    useChannelStore().activeTab = 'gemini'
    const preferences = usePreferencesStore()
    preferences.setClientDisguise('gemini', 'antigravity')
    vi.spyOn(settingsApi, 'setClientDisguise').mockRejectedValue(new Error('保存失败'))
    const notify = vi.fn()
    await useRoutingModes(notify).setClientDisguiseIdentity('off')
    expect(preferences.clientDisguiseByProtocol.gemini).toBe('antigravity')
    expect(notify).toHaveBeenCalledWith(expect.stringContaining('保存失败'), 'error')
  })
})
