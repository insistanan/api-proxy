// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import {
  parseTimerPreferences,
  timerPreferenceKey,
  useTimerPreferences
} from '@/features/usage-journal/forest/timer-preferences'
let pinia: ReturnType<typeof createPinia>
beforeEach(() => {
  localStorage.clear()
  pinia = createPinia()
  setActivePinia(pinia)
})
afterEach(() => disposePinia(pinia))
describe('计时共享偏好', () => {
  it('桌面提醒默认关闭，旧版时长仍可读取', () => {
    expect(parseTimerPreferences(null)).toEqual({ focus: 50, rest: 10, review: 15, desktop: false })
    expect(parseTimerPreferences('{"focus":25,"rest":5,"review":0}')).toEqual({
      focus: 25,
      rest: 5,
      review: 0,
      desktop: false
    })
  })
  it.each(['{}', '{"focus":0,"rest":10,"review":15}', '{"focus":50,"rest":10,"review":15,"desktop":"yes"}', '{bad'])(
    '损坏偏好显式报错 %s',
    raw => {
      expect(() => parseTimerPreferences(raw)).toThrow()
    }
  )
  it('组件共享同一状态且跨标签更新即时生效', () => {
    const first = useTimerPreferences(),
      second = useTimerPreferences()
    first.update({ desktop: true, rest: 5 })
    expect(second.value).toMatchObject({ desktop: true, rest: 5 })
    localStorage.setItem(timerPreferenceKey, '{"focus":25,"rest":7,"review":0,"desktop":false}')
    window.dispatchEvent(new StorageEvent('storage', { key: timerPreferenceKey }))
    expect(first.value).toEqual({ focus: 25, rest: 7, review: 0, desktop: false })
    expect(first.error).toBe('')
  })
  it('外部数据损坏保留当前偏好并显示错误，清空存储恢复默认', () => {
    const store = useTimerPreferences()
    store.update({ focus: 25 })
    localStorage.setItem(timerPreferenceKey, '{bad')
    window.dispatchEvent(new StorageEvent('storage', { key: timerPreferenceKey }))
    expect(store.value.focus).toBe(25)
    expect(store.error).toContain('读取计时偏好失败')
    localStorage.clear()
    window.dispatchEvent(new StorageEvent('storage', { key: null }))
    expect(store.value.focus).toBe(50)
    expect(store.error).toBe('')
  })
})
