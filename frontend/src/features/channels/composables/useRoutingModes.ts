import { runWithBusy } from '@/shared/composables/runWithBusy'
// 渠道页按协议独立管理的自动故障转移（Fuzzy）、熔断机制与客户端伪装开关。
// 开关本体保存在服务端，preferences store 只镜像最近一次已知状态供多处渲染；
// 加载失败时保持“未知”并禁止切换，不用本地缓存冒充服务端配置。
import { computed, ref } from 'vue'
import { ApiError } from '@/shared/services/http'
import { settingsApi } from '@/api/settings'
import { API_TABS, type ApiTab } from '@/features/channels/services/channel-api'
import { useChannelStore } from '@/features/channels/stores/channel'
import { usePreferencesStore } from '@/shared/stores/preferences'
import {
  CLIENT_DISGUISE_PROTOCOLS,
  CLIENT_IDENTITY_OPTIONS,
  clientIdentityLabel,
  type ClientDisguiseIdentity,
  type ClientDisguiseProtocol
} from '@/types'
import type { ToastType } from '@/shared/composables/useToast'

const disguiseClients: Record<ClientDisguiseProtocol, string> = {
  messages: 'Messages',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini'
}

const errorText = (error: unknown) => (error instanceof Error ? error.message : '未知错误')
// 401 由认证流程统一提示，这里不再重复弹出加载失败。
const isAuthFailure = (error: unknown) => error instanceof ApiError && error.status === 401

// 按协议独立的服务端布尔开关：加载失败保持“未知”，切换失败回读真实状态。
// 故障转移与熔断机制共用这套状态机，只有接口与提示文案不同。
interface ProtocolToggleOptions {
  notify: (message: string, type: ToastType) => void
  readStates: () => Partial<Record<ApiTab, boolean>>
  writeState: (protocol: ApiTab, enabled: boolean) => void
  fetchStates: () => Promise<Partial<Record<ApiTab, boolean>>>
  persist: (protocol: ApiTab, enabled: boolean) => Promise<void>
  successMessage: (protocol: ApiTab, enabled: boolean) => string
  loadFailure: string
  toggleFailure: string
}

function useProtocolToggle(options: ProtocolToggleOptions) {
  const channelStore = useChannelStore()
  const saving = ref<Partial<Record<ApiTab, boolean>>>({})
  const loaded = ref(false)
  const loading = computed(() => !!saving.value[channelStore.activeTab])
  const unknown = computed(() => !loaded.value || options.readStates()[channelStore.activeTab] === undefined)
  const enabled = computed(() => options.readStates()[channelStore.activeTab] === true)

  const load = async () => {
    try {
      const states = await options.fetchStates()
      if (API_TABS.some(protocol => typeof states?.[protocol] !== 'boolean')) {
        throw new Error('服务端未返回完整的协议开关状态')
      }
      for (const protocol of API_TABS) options.writeState(protocol, states[protocol]!)
      loaded.value = true
    } catch (error) {
      loaded.value = false
      if (!isAuthFailure(error)) options.notify(options.loadFailure, 'warning')
    }
  }

  const toggle = async () => {
    if (unknown.value || loading.value) return
    const protocol = channelStore.activeTab
    const next = !enabled.value
    saving.value[protocol] = true
    try {
      await options.persist(protocol, next)
      options.writeState(protocol, next)
      options.notify(options.successMessage(protocol, next), 'success')
    } catch (error) {
      if (error instanceof ApiError && error.committed) await load()
      options.notify(`${options.toggleFailure}: ${errorText(error)}`, 'error')
    } finally {
      saving.value[protocol] = false
    }
  }

  return { loading, unknown, enabled, load, toggle }
}

export function useRoutingModes(notify: (message: string, type: ToastType) => void) {
  const channelStore = useChannelStore()
  const preferencesStore = usePreferencesStore()

  const fuzzy = useProtocolToggle({
    notify,
    readStates: () => preferencesStore.fuzzyModeByProtocol,
    writeState: (protocol, enabled) => preferencesStore.setFuzzyMode(protocol, enabled),
    fetchStates: async () => (await settingsApi.getFuzzyMode()).fuzzyModeByProtocol,
    persist: (protocol, enabled) => settingsApi.setFuzzyMode(protocol, enabled),
    successMessage: (protocol, enabled) => `${protocol} 自动故障转移已${enabled ? '启用' : '关闭'}`,
    loadFailure: '加载自动故障转移状态失败，请刷新页面重试',
    toggleFailure: '切换自动故障转移失败'
  })

  const circuit = useProtocolToggle({
    notify,
    readStates: () => preferencesStore.circuitBreakerByProtocol,
    writeState: (protocol, enabled) => preferencesStore.setCircuitBreaker(protocol, enabled),
    fetchStates: async () => (await settingsApi.getCircuitBreaker()).circuitBreakerByProtocol,
    persist: (protocol, enabled) => settingsApi.setCircuitBreaker(protocol, enabled),
    successMessage: (protocol, enabled) => `${protocol} 熔断机制已${enabled ? '启用' : '禁用'}`,
    loadFailure: '加载熔断机制状态失败，请刷新页面重试',
    toggleFailure: '切换熔断机制失败'
  })

  const disguiseLoading = ref(false)
  const disguiseUnknown = ref(false)

  const loadClientDisguise = async () => {
    try {
      const status = await settingsApi.getClientDisguise()
      if (CLIENT_DISGUISE_PROTOCOLS.some(protocol => !status.identitiesByProtocol?.[protocol])) {
        throw new Error('服务端未返回完整的协议身份状态')
      }
      for (const protocol of CLIENT_DISGUISE_PROTOCOLS) {
        preferencesStore.setClientDisguise(protocol, status.identitiesByProtocol[protocol])
      }
      disguiseUnknown.value = false
    } catch (error) {
      disguiseUnknown.value = true
      if (!isAuthFailure(error)) notify('加载客户端伪装状态失败，请刷新页面重试', 'warning')
    }
  }

  const loadModes = () => Promise.all([fuzzy.load(), circuit.load(), loadClientDisguise()])

  const fuzzyEnabled = fuzzy.enabled
  const fuzzyLoading = fuzzy.loading
  const fuzzyUnknown = fuzzy.unknown
  const toggleFuzzyMode = fuzzy.toggle
  const circuitEnabled = circuit.enabled
  const circuitLoading = circuit.loading
  const circuitUnknown = circuit.unknown
  const toggleCircuitBreaker = circuit.toggle

  const fuzzyTooltip = computed(() => {
    if (fuzzyUnknown.value) return '加载失败，请刷新页面'
    return fuzzyEnabled.value
      ? '当前协议已启用故障转移：请求失败时按分组规则尝试后续渠道'
      : '当前协议已关闭故障转移：固定首个渠道，仅重试其 Key 与地址'
  })

  const circuitTooltip = computed(() => {
    if (circuitUnknown.value) return '加载失败，请刷新页面'
    return circuitEnabled.value
      ? '当前协议已启用熔断：失败率超过阈值时暂跳过该渠道与 Key，稍后自动恢复探测'
      : '当前协议已禁用熔断：无论失败率如何都继续调度，仅保留失败统计'
  })

  // 对话入口共享身份选择。
  const disguiseProtocol = computed<ClientDisguiseProtocol | null>(() =>
    channelStore.activeTab === 'chat' ||
    channelStore.activeTab === 'messages' ||
    channelStore.activeTab === 'responses' ||
    channelStore.activeTab === 'gemini'
      ? channelStore.activeTab
      : null
  )
  const disguiseIdentity = computed<ClientDisguiseIdentity>(() => {
    if (!disguiseProtocol.value) return 'off'
    // Gemini 入口固定伪装为 Antigravity CLI，不提供切换。
    if (disguiseProtocol.value === 'gemini') return 'antigravity'
    return preferencesStore.clientDisguiseByProtocol[disguiseProtocol.value] ?? 'off'
  })
  const disguiseEnabled = computed(() => disguiseIdentity.value !== 'off')
  const disguiseLabel = computed(() =>
    disguiseEnabled.value ? `${clientIdentityLabel(disguiseIdentity.value)} 伪装` : '客户端伪装'
  )
  const disguiseOptions = computed(() =>
    disguiseProtocol.value === 'gemini'
      ? [{ label: 'Antigravity', value: 'antigravity' as ClientDisguiseIdentity, active: true }]
      : CLIENT_IDENTITY_OPTIONS.map(option => ({
          ...option,
          active: option.value === disguiseIdentity.value
        }))
  )
  const disguiseTooltip = computed(() => {
    if (!disguiseProtocol.value) return ''
    if (disguiseProtocol.value === 'gemini') return 'Gemini 入口固定伪装为 Antigravity CLI'
    if (disguiseUnknown.value) return '加载失败，请刷新页面'
    return disguiseEnabled.value
      ? `${disguiseClients[disguiseProtocol.value]} 渠道正在伪装为 ${clientIdentityLabel(disguiseIdentity.value)}；点击可切换或关闭`
      : `${disguiseClients[disguiseProtocol.value]} 渠道未启用伪装；点击选择客户端身份`
  })

  const setClientDisguiseIdentity = async (identity: ClientDisguiseIdentity) => {
    const protocol = disguiseProtocol.value
    if (!protocol || disguiseLoading.value) return
    // Gemini 入口固定伪装，不接受切换。
    if (protocol === 'gemini') return
    const previous = disguiseIdentity.value
    if (previous === identity) return
    return runWithBusy(
      disguiseLoading,
      async () => {
        await settingsApi.setClientDisguise(protocol, identity)
        preferencesStore.setClientDisguise(protocol, identity)
        const action = identity === 'off' ? '已关闭' : `已切换为 ${clientIdentityLabel(identity)}`
        notify(`${disguiseClients[protocol]} 客户端伪装${action}`, 'success')
      },
      error => {
        preferencesStore.setClientDisguise(protocol, previous)
        notify(`切换客户端伪装失败: ${errorText(error)}`, 'error')
      }
    )
  }

  return {
    loadModes,
    fuzzyEnabled,
    fuzzyLoading,
    fuzzyUnknown,
    fuzzyTooltip,
    toggleFuzzyMode,
    circuitEnabled,
    circuitLoading,
    circuitUnknown,
    circuitTooltip,
    toggleCircuitBreaker,
    disguiseProtocol,
    disguiseIdentity,
    disguiseEnabled,
    disguiseLabel,
    disguiseOptions,
    disguiseTooltip,
    disguiseLoading,
    disguiseUnknown,
    setClientDisguiseIdentity
  }
}
