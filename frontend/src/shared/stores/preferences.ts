import { defineStore, type PiniaPlugin } from 'pinia'
import { ref } from 'vue'
import type { ApiTab, ClientDisguiseIdentity, ClientDisguiseProtocol } from '@/types'

const PREFERENCES_STORAGE_KEY = 'api-proxy-preferences'

export const persistPreferencesPlugin: PiniaPlugin = ({ store }) => {
  if (store.$id !== 'preferences' || typeof window === 'undefined') return
  try {
    const saved = window.localStorage.getItem(PREFERENCES_STORAGE_KEY)
    if (saved) {
      const parsed: unknown = JSON.parse(saved)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        store.$patch(state => {
          Object.assign(state, parsed)
        })
      }
    }
  } catch (error) {
    console.warn('[preferences] 读取本地偏好失败，将使用默认值', error)
  }
  store.$subscribe(
    (_, state) => {
      try {
        window.localStorage.setItem(PREFERENCES_STORAGE_KEY, JSON.stringify(state))
      } catch (error) {
        console.warn('[preferences] 保存本地偏好失败', error)
      }
    },
    { detached: true }
  )
}

export const usePreferencesStore = defineStore('preferences', () => {
  // 服务端开关按入口协议镜像；加载前保持未知，不使用旧的全局缓存。
  const fuzzyModeByProtocol = ref<Partial<Record<ApiTab, boolean>>>({})

  // 熔断机制开关同样按入口协议镜像，独立于自动故障转移。
  const circuitBreakerByProtocol = ref<Partial<Record<ApiTab, boolean>>>({})

  // 服务端持久化的客户端伪装：每个入口协议单选一个身份。
  const clientDisguiseByProtocol = ref<Partial<Record<ClientDisguiseProtocol, ClientDisguiseIdentity>>>({})

  // 全局统计面板展开状态
  const showGlobalStats = ref(false)
  const headerSoundEnabled = ref(true)
  const autoCheckVersion = ref(true)

  function setFuzzyMode(protocol: ApiTab, enabled: boolean) {
    fuzzyModeByProtocol.value[protocol] = enabled
  }

  function setCircuitBreaker(protocol: ApiTab, enabled: boolean) {
    circuitBreakerByProtocol.value[protocol] = enabled
  }

  function setClientDisguise(protocol: ClientDisguiseProtocol, identity: ClientDisguiseIdentity) {
    clientDisguiseByProtocol.value[protocol] = identity
  }

  return {
    fuzzyModeByProtocol,
    circuitBreakerByProtocol,
    clientDisguiseByProtocol,
    showGlobalStats,
    headerSoundEnabled,
    autoCheckVersion,
    setFuzzyMode,
    setCircuitBreaker,
    setClientDisguise
  }
})
