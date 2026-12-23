import { computed, onScopeDispose, ref, shallowRef, type ComputedRef } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import { requiresSettingsReload, settingsApi } from '@/api/settings'
import {
  API_TAB_LABELS,
  isConversationProtocol,
  CLIENT_IDENTITY_OPTIONS,
  clientIdentityLabel,
  type ApiTab,
  type ClientDisguiseIdentity
} from '@/types'
import type { ToastType } from '@/shared/composables/useToast'

type Notify = (message: string, type: ToastType) => void

// 每次写入固定发起时的协议。结果不明时只重读，状态未确认前不接受下一次写入。
function useProtocolSetting<K extends ApiTab, V extends boolean | ClientDisguiseIdentity>(
  protocol: ComputedRef<K | null>,
  label: string,
  read: (signal: AbortSignal) => Promise<Record<K, V>>,
  persist: (key: K, value: V) => Promise<void>,
  notify: Notify
) {
  const states = shallowRef<Record<K, V>>()
  const saving = ref(false)
  const request = useLatestLoad()
  const session = useAuthStore().requestSignal
  const current = computed(() => (protocol.value ? states.value?.[protocol.value] : undefined))
  const unknown = computed(() => current.value === undefined)

  // 页面按认证代次挂载。离开后不取消已发出的写入，也不再让其回调刷新下一页。
  function clear() {
    request.invalidate()
    states.value = undefined
  }
  session.addEventListener('abort', clear, { once: true })
  onScopeDispose(() => {
    session.removeEventListener('abort', clear)
    clear()
  })

  function reload() {
    if (session.aborted) return
    states.value = undefined
    return request.run(
      read,
      result => {
        states.value = result
      },
      error => notify(`读取${label}状态失败：${apiErrorText(error)}`, 'warning')
    )
  }

  function set(value: V, action: string) {
    const key = protocol.value
    const before = states.value
    if (!key || !before || saving.value || before[key] === value) return
    const name = `${API_TAB_LABELS[key]} ${label}`
    return runWithBusy(
      saving,
      async () => {
        await persist(key, value)
        if (states.value !== before) return
        states.value = { ...before, [key]: value }
        notify(`${name}${action}`, 'success')
      },
      async error => {
        if (states.value !== before) return
        if (!requiresSettingsReload(error)) {
          notify(`切换${name}失败：${apiErrorText(error)}`, 'error')
          return
        }
        const result =
          error instanceof ApiError && error.committed
            ? `已写入，但后续处理失败：${error.message}`
            : `写入结果未确认：${apiErrorText(error)}`
        notify(`${name}${result}。正在重新读取生效值。`, 'warning')
        await reload()
      }
    )
  }
  return { current, unknown, saving, set, load: () => (saving.value ? undefined : reload()) }
}

export function useRoutingModes(channelType: ComputedRef<ApiTab>, notify: Notify) {
  const fuzzy = useProtocolSetting(
    channelType,
    '自动故障转移',
    settingsApi.getFuzzyMode,
    settingsApi.setFuzzyMode,
    notify
  )
  const circuit = useProtocolSetting(
    channelType,
    '熔断机制',
    settingsApi.getCircuitBreaker,
    settingsApi.setCircuitBreaker,
    notify
  )
  const disguiseProtocol = computed(() => (isConversationProtocol(channelType.value) ? channelType.value : null))
  const disguise = useProtocolSetting(
    disguiseProtocol,
    '客户端伪装',
    async signal => (await settingsApi.getClientDisguise(signal)).identitiesByProtocol,
    settingsApi.setClientDisguise,
    notify
  )
  const unavailable = '未能读取当前状态，请刷新重试'
  const fuzzyTooltip = computed(() => {
    if (fuzzy.unknown.value) return unavailable
    return fuzzy.current.value
      ? '当前协议已启用故障转移：请求失败时按分组规则尝试后续渠道'
      : '当前协议已关闭故障转移：固定首个渠道，仅重试其 Key 与地址'
  })
  const circuitTooltip = computed(() => {
    if (circuit.unknown.value) return unavailable
    return circuit.current.value
      ? '当前协议已启用熔断：失败率超过阈值时暂跳过该渠道与 Key，稍后自动恢复探测'
      : '当前协议已禁用熔断：无论失败率如何都继续调度，仅保留失败统计'
  })
  const disguiseEnabled = computed(() => !!disguise.current.value && disguise.current.value !== 'off')
  const disguiseLabel = computed(() => {
    const identity = disguise.current.value
    if (!identity) return '未知'
    return identity === 'off' ? '关' : clientIdentityLabel(identity)
  })
  const disguiseOptions = computed(() =>
    CLIENT_IDENTITY_OPTIONS.map(option => ({
      ...option,
      active: option.value === disguise.current.value
    }))
  )
  const disguiseTooltip = computed(() => {
    const protocol = disguiseProtocol.value
    if (!protocol) return ''
    if (disguise.unknown.value) return unavailable
    if (protocol === 'gemini') return 'Gemini 入口固定伪装为 Antigravity CLI'
    const name = API_TAB_LABELS[protocol]
    return disguiseEnabled.value
      ? `${name} 渠道正在伪装为 ${disguiseLabel.value}；点击可切换或关闭`
      : `${name} 渠道未启用伪装；点击选择客户端身份`
  })

  return {
    loadModes: () => Promise.all([fuzzy.load(), circuit.load(), disguise.load()]),
    fuzzyEnabled: computed(() => fuzzy.current.value === true),
    fuzzyLoading: fuzzy.saving,
    fuzzyUnknown: fuzzy.unknown,
    fuzzyTooltip,
    toggleFuzzyMode: () => fuzzy.set(!fuzzy.current.value, fuzzy.current.value ? '已关闭' : '已启用'),
    circuitEnabled: computed(() => circuit.current.value === true),
    circuitLoading: circuit.saving,
    circuitUnknown: circuit.unknown,
    circuitTooltip,
    toggleCircuitBreaker: () => circuit.set(!circuit.current.value, circuit.current.value ? '已关闭' : '已启用'),
    disguiseProtocol,
    disguiseEnabled,
    disguiseLabel,
    disguiseOptions,
    disguiseTooltip,
    disguiseLoading: disguise.saving,
    disguiseUnknown: disguise.unknown,
    setClientDisguiseIdentity(identity: ClientDisguiseIdentity) {
      if (disguiseProtocol.value === 'gemini') return
      return disguise.set(identity, identity === 'off' ? '已关闭' : `已切换为 ${clientIdentityLabel(identity)}`)
    }
  }
}
