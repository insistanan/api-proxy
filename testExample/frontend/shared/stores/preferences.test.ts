// @vitest-environment jsdom
import { afterEach, expect, it } from 'vitest'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'
import { usePreferencesStore } from '@/shared/stores/preferences'

const key = 'api-proxy-preferences'
afterEach(() => {
  window.localStorage.removeItem(key)
})

it('恢复界面偏好时清除旧的网关状态，后续保存也不写入服务端开关', async () => {
  window.localStorage.setItem(
    key,
    JSON.stringify({
      showGlobalStats: true,
      headerSoundEnabled: false,
      autoCheckVersion: false,
      fuzzyModeByProtocol: { messages: false },
      circuitBreakerByProtocol: { chat: true },
      clientDisguiseByProtocol: { chat: 'codex' }
    })
  )
  const store = usePreferencesStore(createPinia())
  const preferences = { showGlobalStats: true, headerSoundEnabled: false, autoCheckVersion: false }
  expect(store.$state).toEqual(preferences)
  expect(JSON.parse(window.localStorage.getItem(key)!)).toEqual(preferences)
  store.autoCheckVersion = true
  await nextTick()
  expect(JSON.parse(window.localStorage.getItem(key)!)).toEqual({ ...preferences, autoCheckVersion: true })
})
