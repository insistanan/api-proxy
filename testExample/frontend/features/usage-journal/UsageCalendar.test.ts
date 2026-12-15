// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive } from 'vue'
import UsageCalendar from '@/features/usage-journal/UsageCalendar.vue'
import type { JournalDay } from '@/types/usage-journal'

const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function setupCalendar(active = [0, 13], reduced = false) {
  vi.stubGlobal('matchMedia', () => ({ matches: reduced, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  vi.spyOn(Math, 'random').mockReturnValue(0.37)
  const frames = new Map<number, (timestamp: number) => void>()
  let id = 0
  vi.stubGlobal('requestAnimationFrame', (callback: (timestamp: number) => void) => {
    frames.set(++id, callback)
    return id
  })
  vi.stubGlobal('cancelAnimationFrame', (key: number) => frames.delete(key))
  const days: JournalDay[] = Array.from({ length: 14 }, (_, i) => ({
    date: `2026-01-${String(i + 1).padStart(2, '0')}`,
    tokens: active.includes(i) ? 100 : 0,
    coverage: 'complete'
  }))
  const props = reactive({ days, selected: days[0].date, firstYear: 2026, currentYear: 2026, busy: false })
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(UsageCalendar, props) })
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    host.remove()
  })
  const tick = async (time: number) => {
    const pending = [...frames.values()]
    frames.clear()
    pending.forEach(callback => callback(time))
    await nextTick()
  }
  const button = () => [...host.querySelectorAll('button')].find(item => /小蛇/.test(item.textContent || ''))!
  return { host, props, frames, tick, button }
}

describe('用量日历小蛇', () => {
  it('票据切换选中日后同步日期说明、按下状态与键盘入口', async () => {
    const env = setupCalendar([], true)
    env.props.selected = '2026-01-14'
    await nextTick()
    const selected = env.host.querySelector('[data-date="2026-01-14"]')
    expect(selected?.getAttribute('aria-pressed')).toBe('true')
    expect(selected?.getAttribute('tabindex')).toBe('0')
    expect(env.host.querySelector('[data-date="2026-01-01"]')?.getAttribute('aria-pressed')).toBe('false')
    expect(env.host.textContent).toContain('已选 2026-01-14')
  })
  it('吃完后停止调度，不自动清空用量再循环播放', async () => {
    const env = setupCalendar()
    await env.tick(1000)
    for (let i = 1; i <= 100; i++) await env.tick(1000 + i * 110)
    expect(env.frames.size).toBe(0)
    expect(env.host.querySelector('.snake')).toBeNull()
    expect(env.host.querySelectorAll('[data-eaten="true"]')).toHaveLength(0)
    document.dispatchEvent(new Event('visibilitychange'))
    env.props.days = env.props.days.map(day => ({ ...day, tokens: day.tokens * 2 }))
    await nextTick()
    expect(env.frames.size).toBe(0)
    env.button().click()
    await nextTick()
    expect(env.frames.size).toBe(1)
  })

  it('暂停和继续保持蛇头位置，不重新从起点出发', async () => {
    const env = setupCalendar([0, 13])
    await env.tick(1000)
    await env.tick(1220)
    const before = env.host.querySelector('.snake > g')?.getAttribute('transform')
    env.button().click()
    await nextTick()
    expect(env.frames.size).toBe(0)
    env.button().click()
    await nextTick()
    await env.tick(10000)
    expect(env.host.querySelector('.snake > g')?.getAttribute('transform')).toBe(before)
  })

  it('同年用量日期改变但活跃日数相同，重新规划食物位置', async () => {
    const env = setupCalendar([0])
    await env.tick(1000)
    expect(env.host.querySelector('[data-date="2026-01-01"] rect')?.getAttribute('data-eaten')).toBe('true')
    env.props.days = env.props.days.map((day, index) => ({ ...day, tokens: index === 13 ? 100 : 0 }))
    await nextTick()
    await env.tick(2000)
    expect(env.host.querySelector('[data-date="2026-01-01"] rect')?.getAttribute('data-eaten')).toBe('false')
    expect(env.host.querySelector('[data-date="2026-01-14"] rect')?.getAttribute('data-eaten')).toBe('true')
  })

  it('减少动态效果时不调度小蛇', () => {
    const env = setupCalendar([0], true)
    expect(env.frames.size).toBe(0)
    expect(env.host.querySelector('.snake')).toBeNull()
  })
})
