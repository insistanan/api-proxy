import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { useInsightsReviewStore } from '@/features/insights/review/store'
import { insightsReview } from '@/features/insights/review/service'
import { useAuthStore } from '@/shared/stores/auth'
import type { InsightProfile, InsightSession, ReviewReport, ReviewTask } from '@/types/insights'

const profile: InsightProfile = {
  content: '',
  reportCount: 0,
  availableReports: 0,
  model: '',
  status: '',
  error: '',
  updatedAt: 0
}
const task: ReviewTask = {
  id: 'done',
  sessionKey: 'chat:one',
  trigger: 'manual',
  model: 'gpt',
  status: 'completed',
  done: 1,
  total: 1,
  error: '',
  cancelling: false,
  createdAt: 1,
  updatedAt: 1
}
const report: ReviewReport = {
  taskId: 'done',
  sessionKey: 'chat:one',
  model: 'gpt',
  channelName: 'channel',
  turnsCovered: 3,
  createdAt: 1,
  content: { overall: '评价', strengths: [], items: [] }
}
beforeEach(() => {
  setActivePinia(createPinia())
  const entries = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => entries.set(key, value),
    removeItem: (key: string) => entries.delete(key)
  })
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
describe('复盘状态', () => {
  it('搜索和筛选带入分页请求，追加下一页时保留原有结果', async () => {
    const first: InsightSession = {
      key: 'first',
      apiType: 'chat',
      conversationId: 'first',
      clientFamily: '',
      title: '分页',
      firstAt: 1,
      lastAt: 1,
      requestCount: 1,
      userTurns: 3,
      incomplete: false,
      incompleteReason: '',
      contextResets: 0,
      topModel: 'gpt',
      memberKey: 'gpt',
      endedAt: 1,
      hasReport: false
    }
    const second = { ...first, key: 'second' }
    const read = vi
      .spyOn(insightsReview, 'sessions')
      .mockResolvedValueOnce({ sessions: [first], nextCursor: 'page-two' })
      .mockResolvedValueOnce({ sessions: [second], nextCursor: '' })
    const store = useInsightsReviewStore()
    store.search = '分页'
    store.filter = 'unreviewed'
    await store.load()
    await store.load(true)
    expect(read.mock.calls[0][0]).toEqual({ search: '分页', filter: 'unreviewed', cursor: '' })
    expect(read.mock.calls[1][0]).toEqual({ search: '分页', filter: 'unreviewed', cursor: 'page-two' })
    expect(store.sessions.map(session => session.key)).toEqual(['first', 'second'])
  })
  it('pause 只中止轮询，不中断正在进行的列表或详情加载', async () => {
    let detailSignal: AbortSignal | undefined
    let resolveDetail!: (value: { session: InsightSession; turns: [] }) => void
    const session: InsightSession = {
      key: 'chat:one',
      apiType: 'chat',
      conversationId: 'one',
      clientFamily: '',
      title: 't',
      firstAt: 1,
      lastAt: 1,
      requestCount: 1,
      userTurns: 3,
      incomplete: false,
      incompleteReason: '',
      contextResets: 0,
      topModel: 'gpt',
      memberKey: 'gpt',
      endedAt: 1,
      hasReport: false
    }
    vi.spyOn(insightsReview, 'session').mockImplementation((_key, _f, sig) => {
      detailSignal = sig
      return new Promise(done => {
        resolveDetail = done
      })
    })
    vi.spyOn(insightsReview, 'report').mockResolvedValue(report)
    const store = useInsightsReviewStore()
    const selecting = store.select('chat:one')
    store.pause()
    expect(detailSignal?.aborted).toBe(false)
    resolveDetail({ session, turns: [] })
    await selecting
    expect(store.detail?.session.key).toBe('chat:one')
  })
  it('完成报告同步最新会话并清除过期提示，重新复盘失败后保留旧报告', async () => {
    const session: InsightSession = {
      key: 'chat:one',
      apiType: 'chat',
      conversationId: 'one',
      clientFamily: '',
      title: '新分支',
      firstAt: 1,
      lastAt: 1,
      requestCount: 1,
      userTurns: 3,
      incomplete: false,
      incompleteReason: '',
      contextResets: 0,
      topModel: 'gpt',
      memberKey: 'gpt',
      endedAt: 1,
      hasReport: true,
      reportStale: false
    }
    const readSession = vi.spyOn(insightsReview, 'session').mockResolvedValue({ session, turns: [] })
    vi.spyOn(insightsReview, 'tasks').mockResolvedValue({ tasks: [{ ...task, id: 'failed', status: 'failed' }, task] })
    vi.spyOn(insightsReview, 'profile').mockResolvedValue(profile)
    const read = vi.spyOn(insightsReview, 'report').mockResolvedValue(report)
    const store = useInsightsReviewStore()
    store.selectedKey = task.sessionKey
    store.sessions = [{ ...session, reportStale: true }]
    store.detail = { session: { ...session, reportStale: true }, turns: [] }
    await store.poll()
    await store.poll()
    expect(read).toHaveBeenCalledOnce()
    expect(store.report).toEqual(report)
    expect(readSession).toHaveBeenCalledOnce()
    expect(store.detail.session.reportStale).toBe(false)
    expect(store.sessions[0].reportStale).toBe(false)
  })
  it('poll 看到已完成任务后，同步列表里对应会话的已有报告标记', async () => {
    vi.spyOn(insightsReview, 'tasks').mockResolvedValue({ tasks: [task] })
    vi.spyOn(insightsReview, 'profile').mockResolvedValue(profile)
    const store = useInsightsReviewStore()
    store.sessions = [
      {
        key: 'chat:one',
        apiType: 'chat',
        conversationId: 'one',
        clientFamily: '',
        title: 't',
        firstAt: 1,
        lastAt: 1,
        requestCount: 1,
        userTurns: 3,
        incomplete: false,
        incompleteReason: '',
        contextResets: 0,
        topModel: 'gpt',
        memberKey: 'gpt',
        endedAt: 1,
        hasReport: false
      }
    ]
    await store.poll()
    expect(store.sessions[0].hasReport).toBe(true)
  })
  it('认证切换取消轮询，迟到结果不能回填画像或任务', async () => {
    const auth = useAuthStore()
    auth.setApiKey('first')
    auth.confirmAuthentication(auth.generation)
    let resolve!: (value: { tasks: ReviewTask[] }) => void
    let signal: AbortSignal | undefined
    vi.spyOn(insightsReview, 'tasks').mockImplementation(requestSignal => {
      signal = requestSignal
      return new Promise(done => {
        resolve = done
      })
    })
    vi.spyOn(insightsReview, 'profile').mockResolvedValue(profile)
    const store = useInsightsReviewStore()
    const pending = store.poll()
    auth.setApiKey('second')
    await nextTick()
    expect(signal?.aborted).toBe(true)
    resolve({ tasks: [task] })
    await pending
    expect(store.tasks).toEqual([])
    expect(store.profile).toBeUndefined()
  })
})
