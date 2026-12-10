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
  it('固定显示 Antigravity 身份且不可切换', async () => {    useChannelStore().activeTab = 'gemini'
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

describe('熔断机制开关', () => {
  const allProtocols = (value: boolean) => ({
    messages: value, responses: value, gemini: value, chat: value,
    images: value, embeddings: value, decisions: value
  })

  it('按协议加载并在切换后回写偏好', async () => {
    useChannelStore().activeTab = 'chat'
    const preferences = usePreferencesStore()
    vi.spyOn(settingsApi, 'getCircuitBreaker').mockResolvedValue({
      circuitBreakerEnabled: true,
      circuitBreakerByProtocol: { ...allProtocols(true), chat: false }
    })
    const save = vi.spyOn(settingsApi, 'setCircuitBreaker').mockResolvedValue(undefined)
    const notify = vi.fn()
    const modes = useRoutingModes(notify)

    expect(modes.circuitUnknown.value).toBe(true)
    await modes.loadModes()
    expect(modes.circuitUnknown.value).toBe(false)
    expect(modes.circuitEnabled.value).toBe(false)

    await modes.toggleCircuitBreaker()
    expect(save).toHaveBeenCalledWith('chat', true)
    expect(preferences.circuitBreakerByProtocol.chat).toBe(true)
    expect(modes.circuitEnabled.value).toBe(true)
    expect(notify).toHaveBeenCalledWith('chat 熔断机制已启用', 'success')
  })

  it('服务端返回缺协议状态时保持未知且不发送切换请求', async () => {
    useChannelStore().activeTab = 'responses'
    vi.spyOn(settingsApi, 'getCircuitBreaker').mockResolvedValue({
      circuitBreakerEnabled: true,
      circuitBreakerByProtocol: { messages: true } as never
    })
    const save = vi.spyOn(settingsApi, 'setCircuitBreaker').mockResolvedValue(undefined)
    const notify = vi.fn()
    const modes = useRoutingModes(notify)

    await modes.loadModes()
    expect(modes.circuitUnknown.value).toBe(true)
    await modes.toggleCircuitBreaker()
    expect(save).not.toHaveBeenCalled()
    expect(notify).toHaveBeenCalledWith('加载熔断机制状态失败，请刷新页面重试', 'warning')
  })

  it('保存失败时保留原状态并提示错误', async () => {
    useChannelStore().activeTab = 'messages'
    const preferences = usePreferencesStore()
    vi.spyOn(settingsApi, 'getCircuitBreaker').mockResolvedValue({
      circuitBreakerEnabled: true,
      circuitBreakerByProtocol: allProtocols(true)
    })
    vi.spyOn(settingsApi, 'setCircuitBreaker').mockRejectedValue(new Error('网络错误'))
    const notify = vi.fn()
    const modes = useRoutingModes(notify)

    await modes.loadModes()
    await modes.toggleCircuitBreaker()
    expect(preferences.circuitBreakerByProtocol.messages).toBe(true)
    expect(notify).toHaveBeenCalledWith('切换熔断机制失败: 网络错误', 'error')
  })
})
