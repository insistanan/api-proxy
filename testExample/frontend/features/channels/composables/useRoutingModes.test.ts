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
  it('固定显示 Antigravity 身份且不可切换', async () => {
    useChannelStore().activeTab = 'gemini'
    const save = vi.spyOn(settingsApi, 'setClientDisguise')
    const modes = useRoutingModes(vi.fn())
    expect(modes.disguiseProtocol.value).toBe('gemini')
    expect(modes.disguiseIdentity.value).toBe('antigravity')
    expect(modes.disguiseLabel.value).toBe('Antigravity 伪装')
    expect(modes.disguiseOptions.value).toEqual([
      { label: 'Antigravity', value: 'antigravity', active: true }
    ])
    expect(modes.disguiseTooltip.value).toBe('Gemini 入口固定伪装为 Antigravity CLI')
    await modes.setClientDisguiseIdentity('off')
    expect(save).not.toHaveBeenCalled()
  })

  it('其它协议仍可切换并回写偏好', async () => {
    useChannelStore().activeTab = 'messages'
    const preferences = usePreferencesStore()
    preferences.setClientDisguise('messages', 'off')
    const save = vi.spyOn(settingsApi, 'setClientDisguise').mockResolvedValue(undefined)
    const modes = useRoutingModes(vi.fn())
    await modes.setClientDisguiseIdentity('claude-code')
    expect(save).toHaveBeenCalledWith('messages', 'claude-code')
    expect(preferences.clientDisguiseByProtocol.messages).toBe('claude-code')
  })
})
