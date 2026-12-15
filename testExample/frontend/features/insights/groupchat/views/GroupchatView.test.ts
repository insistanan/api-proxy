// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick } from 'vue'
import GroupchatView from '@/features/insights/groupchat/views/GroupchatView.vue'

const fixture = vi.hoisted(() => ({
  refresh: vi.fn<() => Promise<void>>(),
  pause: vi.fn(),
  settings: {
    fallbackProtocol: '',
    review: { autoEnabled: false, model: '' },
    groupChat: { enabled: true, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
  },
  status: { runningChatRound: '', today: { chatCalls: 60 }, extraction: { requestLogsEnabled: true, lastError: '' } }
}))
vi.mock('@/features/insights/groupchat/stores/chat', () => ({
  useGroupchatStore: () => ({
    messages: [],
    members: [
      { key: 'gpt', nickname: '龙王', family: 'gpt', summaryCount: 3 },
      { key: 'gemini', nickname: '咕咕', family: 'gemini', summaryCount: 3 }
    ],
    jobs: [],
    error: '',
    settings: fixture.settings,
    status: fixture.status,
    poll: fixture.refresh,
    refresh: vi.fn(),
    pause: fixture.pause,
    reset: vi.fn(),
    earlier: vi.fn()
  })
}))
vi.mock('@/shared/stores/auth', () => ({ useAuthStore: () => ({ generation: 1, isAuthenticated: true }) }))
vi.mock('@/features/insights/settings', () => ({ InsightsSettingsDialog: { render: () => null } }))
vi.mock('@/features/insights/groupchat/components/MemberDialog.vue', () => ({ default: { render: () => null } }))
vi.mock('@/features/insights/groupchat/components/MemberAvatar.vue', () => ({ default: { render: () => null } }))
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({ default: { render: () => null } }))

const cleanups: Array<() => void> = []
beforeEach(() => {
  vi.useFakeTimers()
  fixture.refresh.mockReset().mockResolvedValue()
  fixture.pause.mockReset()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
})
afterEach(() => {
  for (const cleanup of cleanups.splice(0)) cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})
function mount() {
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp(GroupchatView)
  app.mount(host)
  let mounted = true
  const unmount = () => {
    if (mounted) app.unmount()
    mounted = false
    host.remove()
  }
  cleanups.push(unmount)
  return { unmount, host }
}
describe('主人不在家页面', () => {
  it('隐藏时暂停，恢复后只保留一条轮询，卸载后停止', async () => {
    let resolve!: () => void
    fixture.refresh.mockImplementationOnce(
      () =>
        new Promise<void>(done => {
          resolve = done
        })
    )
    const { unmount } = mount()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(fixture.pause).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(20000)
    expect(fixture.refresh).toHaveBeenCalledOnce()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await nextTick()
    resolve()
    await nextTick()
    await vi.advanceTimersByTimeAsync(10000)
    expect(fixture.refresh).toHaveBeenCalledTimes(3)
    unmount()
    await vi.advanceTimersByTimeAsync(20000)
    expect(fixture.refresh).toHaveBeenCalledTimes(3)
  })
  it('主人输入禁用，达到每日上限时禁止手动发言并解释原因', () => {
    const { host } = mount()
    expect(host.querySelector('input:not(:disabled), textarea:not(:disabled), [contenteditable="true"]')).toBeNull()
    const talk = [...host.querySelectorAll('button')].find(button => button.textContent?.includes('让大家聊几句'))
    expect(talk?.disabled).toBe(true)
    expect(host.textContent).toContain('今日调用次数已用完')
  })
})
