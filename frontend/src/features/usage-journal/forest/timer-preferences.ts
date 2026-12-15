import { ref, onScopeDispose } from 'vue'
import { defineStore } from 'pinia'

export const timerPreferenceKey = 'api-proxy-forest-timer-preferences'
export interface TimerPreferences {
  focus: number
  rest: number
  review: number
  desktop: boolean
}
const defaults = (): TimerPreferences => ({ focus: 50, rest: 10, review: 15, desktop: false })
const validMinutes = (value: unknown, minimum: number) =>
  typeof value === 'number' && Number.isInteger(value) && value >= minimum && value <= 240
export function parseTimerPreferences(raw: string | null): TimerPreferences {
  if (raw === null) return defaults()
  const value = JSON.parse(raw)
  if (
    !value ||
    !validMinutes(value.focus, 1) ||
    !validMinutes(value.rest, 1) ||
    !validMinutes(value.review, 0) ||
    (value.desktop !== undefined && typeof value.desktop !== 'boolean')
  )
    throw new Error('保存的计时偏好无效')
  return { focus: value.focus, rest: value.rest, review: value.review, desktop: value.desktop ?? false }
}
export const useTimerPreferences = defineStore('forest-timer-preferences', () => {
  const value = ref(defaults()),
    error = ref('')
  function reload() {
    try {
      value.value = parseTimerPreferences(window.localStorage.getItem(timerPreferenceKey))
      error.value = ''
    } catch (cause) {
      error.value = `读取计时偏好失败：${cause instanceof Error ? cause.message : String(cause)}`
    }
  }
  function update(input: Partial<TimerPreferences>) {
    try {
      const next = parseTimerPreferences(JSON.stringify({ ...value.value, ...input }))
      window.localStorage.setItem(timerPreferenceKey, JSON.stringify(next))
      value.value = next
      error.value = ''
    } catch (cause) {
      error.value = `保存计时偏好失败：${cause instanceof Error ? cause.message : String(cause)}`
    }
  }
  function changed(event: StorageEvent) {
    if (event.key === timerPreferenceKey || event.key === null) reload()
  }
  reload()
  window.addEventListener('storage', changed)
  onScopeDispose(() => window.removeEventListener('storage', changed))
  return { value, error, update }
})
