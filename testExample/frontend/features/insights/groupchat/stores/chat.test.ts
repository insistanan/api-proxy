import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { mergeChatMessages, useGroupchatStore } from '@/features/insights/groupchat/stores/chat'
import { groupchat } from '@/features/insights/groupchat/services/chat'
import { insightsSettings } from '@/features/insights/settings'
import { useAuthStore } from '@/shared/stores/auth'
import type { ChatMessage } from '@/types/insights'

const message = (id: number, kind: ChatMessage['kind'] = 'text'): ChatMessage => ({
  id,
  kind,
  roundId: 'r',
  memberKey: 'gpt',
  content: '消息',
  mediaId: '',
  visibleAt: 1,
  createdAt: 1
})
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
describe('群消息状态', () => {
  it('普通轮询收到入群通知时，同批更新右侧成员而不等待慢轮询', async () => {
    const auth = useAuthStore()
    auth.setApiKey('first')
    auth.confirmAuthentication(auth.generation)
    vi.spyOn(groupchat, 'messages')
      .mockResolvedValueOnce({ messages: [message(1)], updates: [] })
      .mockResolvedValueOnce({
        messages: [{ ...message(2, 'system'), memberKey: '', content: '小G娘加入了群聊' }],
        updates: []
      })
    const people = vi.spyOn(groupchat, 'members').mockResolvedValue({ members: [] })
    vi.spyOn(groupchat, 'jobs').mockResolvedValue({ jobs: [] })
    vi.spyOn(insightsSettings, 'get').mockResolvedValue({
      fallbackProtocol: '',
      review: { autoEnabled: false, model: '' },
      groupChat: { enabled: true, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
    })
    vi.spyOn(insightsSettings, 'status').mockResolvedValue({
      sessions: 0,
      userTurns: 0,
      today: { chatCalls: 0, backgroundCalls: 0 },
      runningReviewTask: '',
      runningChatRound: '',
      runningBackgrounds: 0,
      extraction: { requestLogsEnabled: true, running: false, lastRunAt: 0, lastSuccessAt: 0, lastError: '' }
    })
    const store = useGroupchatStore()
    await store.poll()
    people.mockResolvedValue({
      members: [
        {
          key: 'grok',
          family: 'grok',
          displayName: 'Grok',
          nickname: '小G娘',
          topModel: 'grok-4',
          routing: { protocol: '', poolId: '', channelId: '', model: '' },
          persona: '成员设定',
          personaLocked: false,
          personaSummaryCount: 3,
          personaUpdatedAt: 1,
          avatarMediaId: '',
          joinedAt: 1,
          lastSpokeAt: 0,
          offlineReason: '',
          summaryCount: 3,
          latestSummaryAt: 1
        }
      ]
    })
    await store.poll()
    expect(store.messages[1].content).toBe('小G娘加入了群聊')
    expect(store.members.map(member => member.key)).toEqual(['grok'])
  })
  it('替换画图占位、合并历史并按消息 ID 去重排序', () => {
    const merged = mergeChatMessages(
      [message(3, 'drawing'), message(2)],
      [{ ...message(3, 'image'), mediaId: 'picture' }, message(1)]
    )
    expect(merged.map(item => item.id)).toEqual([1, 2, 3])
    expect(merged[2]).toMatchObject({ kind: 'image', mediaId: 'picture' })
  })
  it('占位更新不跨过增量分页游标，暂停后可继续读取', async () => {
    const auth = useAuthStore()
    auth.setApiKey('first')
    auth.confirmAuthentication(auth.generation)
    const read = vi
      .spyOn(groupchat, 'messages')
      .mockResolvedValueOnce({ messages: [message(1, 'drawing')], updates: [] })
      .mockResolvedValueOnce({ messages: [message(2)], updates: [message(1, 'image'), message(100)] })
      .mockResolvedValueOnce({ messages: [message(3)], updates: [] })
    vi.spyOn(groupchat, 'members').mockResolvedValue({ members: [] })
    vi.spyOn(groupchat, 'jobs').mockResolvedValue({ jobs: [] })
    vi.spyOn(insightsSettings, 'get').mockResolvedValue({
      fallbackProtocol: '',
      review: { autoEnabled: false, model: '' },
      groupChat: { enabled: true, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
    })
    vi.spyOn(insightsSettings, 'status').mockResolvedValue({
      sessions: 0,
      userTurns: 0,
      today: { chatCalls: 0, backgroundCalls: 0 },
      runningReviewTask: '',
      runningChatRound: '',
      runningBackgrounds: 0,
      extraction: { requestLogsEnabled: true, running: false, lastRunAt: 0, lastSuccessAt: 0, lastError: '' }
    })
    const store = useGroupchatStore()
    await store.refresh()
    await store.refresh()
    expect(store.messages.map(item => item.id)).toEqual([1, 2])
    expect(store.messages[0].kind).toBe('image')
    store.pause()
    await store.refresh()
    expect(read.mock.calls[1][0]).toEqual({ after: '1', refresh: '1' })
    expect(read.mock.calls[2][0]).toEqual({ after: '2' })
    expect(store.messages.map(item => item.id)).toEqual([1, 2, 3])
  })
  it('认证变化取消请求，迟到结果不能回填旧群聊', async () => {
    const auth = useAuthStore()
    auth.setApiKey('first')
    auth.confirmAuthentication(auth.generation)
    let resolve!: (value: { messages: ChatMessage[]; updates: ChatMessage[] }) => void
    let signal: AbortSignal | undefined
    vi.spyOn(groupchat, 'messages').mockImplementation((_query, requestSignal) => {
      signal = requestSignal
      return new Promise(done => {
        resolve = done
      })
    })
    vi.spyOn(groupchat, 'members').mockResolvedValue({ members: [] })
    vi.spyOn(groupchat, 'jobs').mockResolvedValue({ jobs: [] })
    vi.spyOn(insightsSettings, 'get').mockResolvedValue({
      fallbackProtocol: '',
      review: { autoEnabled: false, model: '' },
      groupChat: { enabled: true, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
    })
    vi.spyOn(insightsSettings, 'status').mockResolvedValue({
      sessions: 0,
      userTurns: 0,
      today: { chatCalls: 0, backgroundCalls: 0 },
      runningReviewTask: '',
      runningChatRound: '',
      runningBackgrounds: 0,
      extraction: { requestLogsEnabled: true, running: false, lastRunAt: 0, lastSuccessAt: 0, lastError: '' }
    })
    const store = useGroupchatStore()
    const pending = store.refresh()
    auth.setApiKey('second')
    await nextTick()
    expect(signal?.aborted).toBe(true)
    resolve({ messages: [message(1)], updates: [] })
    await pending
    expect(store.messages).toEqual([])
    expect(store.members).toEqual([])
    expect(store.settings).toBeUndefined()
  })
  it('轮询在途时用户操作触发的全量刷新不会丢失，会排队补跑一次', async () => {
    const auth = useAuthStore()
    auth.setApiKey('first')
    auth.confirmAuthentication(auth.generation)
    let resolveFirst!: (value: { messages: ChatMessage[]; updates: ChatMessage[] }) => void
    const read = vi
      .spyOn(groupchat, 'messages')
      .mockImplementationOnce(
        () =>
          new Promise(done => {
            resolveFirst = done
          })
      )
      .mockResolvedValueOnce({ messages: [message(2)], updates: [] })
    vi.spyOn(groupchat, 'members').mockResolvedValue({ members: [] })
    vi.spyOn(groupchat, 'jobs').mockResolvedValue({ jobs: [] })
    const getSettings = vi.spyOn(insightsSettings, 'get').mockResolvedValue({
      fallbackProtocol: '',
      review: { autoEnabled: false, model: '' },
      groupChat: { enabled: true, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
    })
    vi.spyOn(insightsSettings, 'status').mockResolvedValue({
      sessions: 0,
      userTurns: 0,
      today: { chatCalls: 0, backgroundCalls: 0 },
      runningReviewTask: '',
      runningChatRound: '',
      runningBackgrounds: 0,
      extraction: { requestLogsEnabled: true, running: false, lastRunAt: 0, lastSuccessAt: 0, lastError: '' }
    })
    const store = useGroupchatStore()
    store.settings = {
      fallbackProtocol: '',
      review: { autoEnabled: false, model: '' },
      groupChat: { enabled: false, timedSpeech: true, dailyCallLimit: 60, intervalMinutes: 30 }
    }
    const first = store.poll() // 非全量轮询（settings 已有）
    const queued = store.refresh() // 用户保存设置后触发全量刷新
    resolveFirst({ messages: [message(1)], updates: [] })
    await first
    await queued
    await nextTick()
    expect(read).toHaveBeenCalledTimes(2)
    expect(getSettings).toHaveBeenCalled()
    expect(store.settings?.groupChat.enabled).toBe(true)
  })
})
