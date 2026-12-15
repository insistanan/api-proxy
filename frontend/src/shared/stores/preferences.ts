import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { ApiTab, ClientDisguiseIdentity, ClientDisguiseProtocol } from '@/types'

/**
 * 用户偏好设置 Store
 *
 * 职责：
 * - 管理 Fuzzy 模式开关
 * - 管理各协议全局客户端伪装身份
 * - 管理全局统计面板展开状态
 * - 自动持久化到 localStorage
 */
export const usePreferencesStore = defineStore(
  'preferences',
  () => {
    // ===== 状态 =====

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

    // ===== 操作方法 =====

    /**
     * 设置 Fuzzy 模式
     */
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
      // 状态
      fuzzyModeByProtocol,
      circuitBreakerByProtocol,
      clientDisguiseByProtocol,
      showGlobalStats,
      headerSoundEnabled,
      autoCheckVersion,

      // 方法
      setFuzzyMode,
      setCircuitBreaker,
      setClientDisguise
    }
  },
  {
    // 持久化配置
    persist: {
      key: 'api-proxy-preferences',
      // 使用条件判断避免在非浏览器环境（SSR、Node 测试）中崩溃
      storage: typeof window !== 'undefined' ? localStorage : undefined
    }
  }
)
