// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import ForestReminder from '@/features/usage-journal/forest/ForestReminder.vue'
import { useForest, forestApi } from '@/features/usage-journal/forest/store'
import { useUsageJournal } from '@/features/usage-journal/store'
import { useNotificationStore } from '@/shared/stores/notifications'
import { useTimerPreferences } from '@/features/usage-journal/forest/timer-preferences'
import type { ForestTimer } from '@/types/forest'
vi.mock('@/shared/composables/useToast', () => ({ useToast: () => ({ showToast: vi.fn() }) }))
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})
const settle = async () => {
  for (let i = 0; i < 12; i++) {
    await Promise.resolve()
    await nextTick()
  }
}
function mountReminder(instance = 'current') {
  vi.useFakeTimers()
  localStorage.clear()
  const pinia = createPinia()
  setActivePinia(pinia)
  const forest = useForest(),
    journal = useUsageJournal(),
    notifications = useNotificationStore()
  journal.status = { enabledAt: '2026-12-06', timeZone: 'Asia/Shanghai', today: '2026-12-06', syncIssue: false }
  const timer = {
    revision: 1,
    mode: '',
    started: 0,
    due: 0,
    duration: 0,
    left: 0,
    waitStarted: 0,
    waitDue: 0,
    serverNow: 4000000,
    auto: { enabled: true, pending: true, windowStart: 1000, activeMs: 3000000, snoozedUntil: 0, seq: 1 }
  } as ForestTimer
  vi.spyOn(forest, 'refreshTimer').mockImplementation(async () => {
    forest.timer = { ...timer, auto: { ...timer.auto } }
  })
  vi.spyOn(forestApi, 'visit').mockResolvedValue(null)
  vi.spyOn(forestApi, 'events').mockImplementation(async () => ({ instance, cursor: 0, more: false, events: [] }))
  const host = document.createElement('div'),
    app = createApp({ render: () => h(ForestReminder) })
  app.use(pinia)
  document.body.append(host)
  const mount = () => app.mount(host)
  cleanups.push(() => {
    app.unmount()
    disposePinia(pinia)
    host.remove()
  })
  return { forest, notifications, timer, mount }
}
describe('森林提醒', () => {
  it('自动休息按窗口和序号只提醒一次，推迟后的新序号可再提醒', async () => {
    const env = mountReminder()
    env.mount()
    await settle()
    expect(env.notifications.messages.map(row => row.key)).toEqual(['forest-timer:auto-rest:1000:1'])
    await vi.advanceTimersByTimeAsync(30000)
    await settle()
    expect(env.notifications.messages).toHaveLength(1)
    env.timer.auto.seq = 2
    await vi.advanceTimersByTimeAsync(30000)
    await settle()
    expect(env.notifications.messages.map(row => row.key)).toEqual([
      'forest-timer:auto-rest:1000:2',
      'forest-timer:auto-rest:1000:1'
    ])
  })
  it('实例变化静默清理旧森林和计时通知，保留其他业务消息并清理场景', async () => {
    const env = mountReminder('new')
    env.timer.auto.pending = false
    localStorage.setItem('api-proxy-forest-news', '{"instance":"old","cursor":12}')
    localStorage.setItem('api-proxy-forest-reminders', 'forest-timer:focus:old,forest-timer:auto-rest:1000:1')
    for (const key of [
      'forest:old:bird',
      'forest-timer:focus:old',
      'forest-timer:rest:old',
      'forest-timer:wait:old',
      'forest-timer:auto-rest:1000:1',
      'focus:other-feature',
      'gate:keep'
    ])
      env.notifications.addMessage(key, 'info', { key, level: 'notice', desktop: false })
    const clear = vi.spyOn(env.forest, 'clearScene')
    env.mount()
    await settle()
    expect(env.notifications.messages.map(row => row.key)).toEqual(['gate:keep', 'focus:other-feature'])
    expect(localStorage.getItem('api-proxy-forest-reminders')).toBeNull()
    expect(JSON.parse(localStorage.getItem('api-proxy-forest-news')!).instance).toBe('new')
    expect(clear).toHaveBeenCalledOnce()
  })
  it('提醒读取共享桌面偏好，跨标签打开后下一条提醒立即采用', async () => {
    const notify = vi.fn(function () {
      return {}
    })
    Object.defineProperty(notify, 'permission', { value: 'granted' })
    vi.stubGlobal('Notification', notify)
    vi.stubGlobal('isSecureContext', true)
    const env = mountReminder()
    env.mount()
    await settle()
    expect(notify).not.toHaveBeenCalled()
    const preferences = useTimerPreferences()
    localStorage.setItem('api-proxy-forest-timer-preferences', JSON.stringify({ ...preferences.value, desktop: true }))
    window.dispatchEvent(new StorageEvent('storage', { key: 'api-proxy-forest-timer-preferences' }))
    env.timer.auto.seq = 2
    await vi.advanceTimersByTimeAsync(30000)
    await settle()
    expect(notify).toHaveBeenCalledOnce()
  })
})
