// 渠道页按协议独立管理的自动故障转移（Fuzzy）与客户端伪装开关。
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

const errorText = (error: unknown) => error instanceof Error ? error.message : '未知错误'
// 401 由认证流程统一提示，这里不再重复弹出加载失败。
const isAuthFailure = (error: unknown) => error instanceof ApiError && error.status === 401

export function useRoutingModes(notify: (message: string, type: ToastType) => void) {
  const channelStore = useChannelStore()
  const preferencesStore = usePreferencesStore()

  const fuzzySaving = ref<Partial<Record<ApiTab, boolean>>>({})
  const fuzzyLoaded = ref(false)
  const fuzzyLoading = computed(() => !!fuzzySaving.value[channelStore.activeTab])
  const fuzzyUnknown = computed(() => !fuzzyLoaded.value || preferencesStore.fuzzyModeByProtocol[channelStore.activeTab] === undefined)
  const fuzzyEnabled = computed(() => preferencesStore.fuzzyModeByProtocol[channelStore.activeTab] === true)
  const disguiseLoading = ref(false)
  const disguiseUnknown = ref(false)

  const loadFuzzyMode = async () => {
    try {
      const { fuzzyModeByProtocol } = await settingsApi.getFuzzyMode()
      if (API_TABS.some(protocol => typeof fuzzyModeByProtocol?.[protocol] !== 'boolean')) {
        throw new Error('服务端未返回完整的协议故障转移状态')
      }
      for (const protocol of API_TABS) preferencesStore.setFuzzyMode(protocol, fuzzyModeByProtocol[protocol])
      fuzzyLoaded.value = true
    } catch (error) {
      fuzzyLoaded.value = false
      if (!isAuthFailure(error)) notify('加载自动故障转移状态失败，请刷新页面重试', 'warning')
    }
  }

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

  const loadModes = () => Promise.all([loadFuzzyMode(), loadClientDisguise()])

  const toggleFuzzyMode = async () => {
    if (fuzzyUnknown.value || fuzzyLoading.value) return
    const protocol = channelStore.activeTab
    const next = !fuzzyEnabled.value
    fuzzySaving.value[protocol] = true
    try {
      await settingsApi.setFuzzyMode(protocol, next)
      preferencesStore.setFuzzyMode(protocol, next)
      notify(`${protocol} 自动故障转移已${next ? '启用' : '关闭'}`, 'success')
    } catch (error) {
      if (error instanceof ApiError && error.committed) await loadFuzzyMode()
      notify(`切换自动故障转移失败: ${errorText(error)}`, 'error')
    } finally {
      fuzzySaving.value[protocol] = false
    }
  }

  const fuzzyTooltip = computed(() => {
    if (fuzzyUnknown.value) return '加载失败，请刷新页面'
    return fuzzyEnabled.value
      ? '当前协议已启用故障转移：请求失败时按分组规则尝试后续渠道'
      : '当前协议已关闭故障转移：固定首个渠道，仅重试其 Key 与地址'
  })

  // 三种原生客户端对应的协议都提供快捷入口。
  const disguiseProtocol = computed<ClientDisguiseProtocol | null>(() =>
    channelStore.activeTab === 'messages' || channelStore.activeTab === 'responses' || channelStore.activeTab === 'gemini' ? channelStore.activeTab : null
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
    disguiseLoading.value = true
    try {
      await settingsApi.setClientDisguise(protocol, identity)
      preferencesStore.setClientDisguise(protocol, identity)
      const action = identity === 'off' ? '已关闭' : `已切换为 ${clientIdentityLabel(identity)}`
      notify(`${disguiseClients[protocol]} 客户端伪装${action}`, 'success')
    } catch (error) {
      preferencesStore.setClientDisguise(protocol, previous)
      notify(`切换客户端伪装失败: ${errorText(error)}`, 'error')
    } finally {
      disguiseLoading.value = false
    }
  }

  return {
    loadModes,
    fuzzyEnabled, fuzzyLoading, fuzzyUnknown, fuzzyTooltip, toggleFuzzyMode,
    disguiseProtocol, disguiseIdentity, disguiseEnabled, disguiseLabel, disguiseOptions, disguiseTooltip,
    disguiseLoading, disguiseUnknown, setClientDisguiseIdentity
  }
}
