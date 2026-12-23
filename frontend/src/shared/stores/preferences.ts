import { defineStore } from 'pinia'
import { reactive, toRefs, watch } from 'vue'

const PREFERENCES_STORAGE_KEY = 'api-proxy-preferences'

// 本地只保存界面偏好。入口开关与身份由网关提供，不跨登录会话缓存。
export const usePreferencesStore = defineStore('preferences', () => {
  const preferences = reactive({ showGlobalStats: false, headerSoundEnabled: true, autoCheckVersion: true })
  if (typeof window !== 'undefined') {
    let rewrite = false
    try {
      const saved = window.localStorage.getItem(PREFERENCES_STORAGE_KEY)
      if (saved) {
        const data: unknown = JSON.parse(saved)
        if (!data || typeof data !== 'object' || Array.isArray(data)) throw new Error('本地偏好格式无效')
        for (const key of Object.keys(preferences) as (keyof typeof preferences)[]) {
          const value: unknown = Reflect.get(data, key)
          if (typeof value === 'boolean') preferences[key] = value
        }
        rewrite = Object.keys(data).some(key => !Object.prototype.hasOwnProperty.call(preferences, key))
      }
    } catch (error) {
      console.warn('[preferences] 读取本地偏好失败，将使用默认值', error)
    }
    watch(
      preferences,
      value => {
        try {
          window.localStorage.setItem(PREFERENCES_STORAGE_KEY, JSON.stringify(value))
        } catch (error) {
          console.warn('[preferences] 保存本地偏好失败', error)
        }
      },
      { immediate: rewrite }
    )
  }
  return toRefs(preferences)
})
