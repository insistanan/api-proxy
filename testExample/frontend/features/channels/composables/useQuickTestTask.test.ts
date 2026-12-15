// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/shared/stores/auth'
import { useQuickTestTask } from '@/features/channels/composables/useQuickTestTask'
import { latestQuickTest, startQuickTest, stopQuickTest } from '@/features/channels/services/quick-tests'
import type { QuickTestTask } from '@/types/quick-test'

vi.mock('@/features/channels/services/quick-tests', () => ({
  latestQuickTest: vi.fn(),
  startQuickTest: vi.fn(),
  stopQuickTest: vi.fn()
}))
const running: QuickTestTask = {
  id: 'task-id',
  status: 'running',
  createdAt: 1,
  updatedAt: 1,
  plan: {
    protocol: 'chat',
    channelId: 'channel-a',
    model: 'model-a',
    mode: 'message',
    inputs: [{ kind: 'message', effort: '', body: {} }]
  },
  results: []
}
const cleanups: Array<() => void> = []
beforeEach(() => {
  vi.useFakeTimers()
  vi.resetAllMocks()
  setActivePinia(createPinia())
  const auth = useAuthStore()
  auth.setApiKey('test-key')
  auth.confirmAuthentication(auth.generation)
})
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.useRealTimers()
})
async function flush() {
  await Promise.resolve()
  await Promise.resolve()
  await nextTick()
}
function mount() {
  let jobs!: ReturnType<typeof useQuickTestTask>
  const host = document.createElement('div')
  const app = createApp({
    setup() {
      jobs = useQuickTestTask(
        () => 'channel-a',
        () => 'chat',
        'message'
      )
      return () => h('div')
    }
  })
  app.mount(host)
  let mounted = true
  const unmount = () => {
    if (mounted) {
      app.unmount()
      mounted = false
    }
  }
  cleanups.push(unmount)
  return { jobs, unmount }
}

describe('后台快捷测试查看器', () => {
  it('关闭查看器只停止轮询，重开恢复同一任务结果且不重发模型请求', async () => {
    vi.mocked(latestQuickTest).mockResolvedValueOnce({ task: null })
    vi.mocked(startQuickTest).mockResolvedValue(running)
    const first = mount()
    await flush()
    await first.jobs.start('model-a', running.plan.inputs)
    expect(first.jobs.running.value).toBe(true)
    first.unmount()
    await vi.advanceTimersByTimeAsync(5000)
    expect(latestQuickTest).toHaveBeenCalledTimes(1)
    expect(stopQuickTest).not.toHaveBeenCalled()
    const completed = {
      ...running,
      status: 'completed' as const,
      results: [{ kind: 'message' as const, status: 'passed' as const, detail: '完成', text: '后台完成的回答' }]
    }
    vi.mocked(latestQuickTest).mockResolvedValueOnce({ task: completed })
    const reopened = mount()
    await flush()
    expect(reopened.jobs.task.value?.results[0]?.text).toBe('后台完成的回答')
    expect(startQuickTest).toHaveBeenCalledTimes(1)
  })

  it('只有主动点击停止才停止任务；运行中禁止重复提交', async () => {
    vi.mocked(latestQuickTest).mockResolvedValueOnce({ task: running })
    vi.mocked(stopQuickTest).mockResolvedValue({ ...running, status: 'cancelled' })
    const { jobs } = mount()
    await flush()
    await jobs.start('model-a', running.plan.inputs)
    expect(startQuickTest).not.toHaveBeenCalled()
    await jobs.stop()
    expect(stopQuickTest).toHaveBeenCalledWith(running, expect.any(AbortSignal))
    expect(jobs.running.value).toBe(false)
  })

  it('认证改变后丢弃迟到的旧查看结果', async () => {
    let resolve!: (value: { task: QuickTestTask | null }) => void
    vi.mocked(latestQuickTest)
      .mockReturnValueOnce(
        new Promise(done => {
          resolve = done
        })
      )
      .mockResolvedValue({ task: null })
    const { jobs } = mount()
    useAuthStore().clearAuth()
    await flush()
    resolve({ task: running })
    await flush()
    expect(jobs.task.value).toBeNull()
  })
})
