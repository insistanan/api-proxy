// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import ForestTimer from '@/features/usage-journal/forest/ForestTimer.vue'
import { useForest } from '@/features/usage-journal/forest/store'
import { useTimerPreferences } from '@/features/usage-journal/forest/timer-preferences'
import { ApiError } from '@/shared/services/http'
import type { ForestTimer as Timer } from '@/types/forest'
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  localStorage.clear()
})
async function settle() {
  for (let i = 0; i < 10; i++) {
    await Promise.resolve()
    await nextTick()
  }
}
async function setup(pending = false) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const forest = useForest(),
    preferences = useTimerPreferences()
  forest.timer = {
    mode: '',
    revision: 1,
    serverNow: Date.now(),
    auto: { enabled: true, pending, seq: 1, activeMs: 3000000 }
  } as Timer
  const command = vi.spyOn(forest, 'command').mockResolvedValue(undefined)
  const auto = vi.spyOn(forest, 'autoBreak').mockResolvedValue(undefined)
  const refresh = vi.spyOn(forest, 'refreshTimer').mockResolvedValue(undefined)
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(ForestTimer) })
  app.use(pinia)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    disposePinia(pinia)
    host.remove()
  })
  await settle()
  const click = async (text: string) => {
    ;[...host.querySelectorAll('button')].find(button => button.textContent?.includes(text))!.click()
    await settle()
  }
  return { host, forest, preferences, command, auto, refresh, click }
}
describe('森林计时设置与自动休息横幅', () => {
  it('自动提醒默认开、桌面默认关，关闭走后端；权限拒绝不保存桌面开启', async () => {
    const env = await setup()
    const inputs = env.host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')
    expect(inputs[0].checked).toBe(true)
    expect(inputs[1].checked).toBe(false)
    inputs[0].click()
    await settle()
    expect(env.auto).toHaveBeenCalledWith('disable')
    vi.stubGlobal('isSecureContext', true)
    vi.stubGlobal('Notification', { permission: 'denied' })
    inputs[1].click()
    await settle()
    expect(env.preferences.value.desktop).toBe(false)
    expect(env.host.textContent).toContain('请在浏览器站点设置中允许通知')
    vi.stubGlobal('Notification', { permission: 'granted' })
    inputs[1].checked = true
    inputs[1].dispatchEvent(new Event('change'))
    await settle()
    expect(env.preferences.value.desktop).toBe(true)
  })
  it('待提醒允许推迟或按偏好开始休息，冲突显示原因并同步，不自动重试', async () => {
    const env = await setup(true)
    env.auto.mockRejectedValueOnce(new ApiError('计时已在另一标签更新', 409))
    await env.click('再干一会儿')
    expect(env.auto).toHaveBeenCalledWith('snooze')
    expect(env.auto).toHaveBeenCalledTimes(1)
    expect(env.refresh).toHaveBeenCalledOnce()
    expect(env.host.textContent).toContain('计时已在另一标签更新')
    env.preferences.update({ rest: 15 })
    await nextTick()
    await env.click('休息 15 分钟')
    expect(env.command).toHaveBeenCalledWith('rest', 15)
    expect(env.command).toHaveBeenCalledOnce()
  })
})
