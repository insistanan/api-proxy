// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import ConversationWorkspace from '@/app/pages/ConversationWorkspace.vue'
import { localHistory } from '@/api/local-sessions'
import { followingAtBottom, turnAt } from '@/features/clients/history/useHistoryPages'
import type { HistoryListing, HistoryPage, LocalSession } from '@/types/agent-history'

vi.mock('@/shared/stores/auth', () => ({
  useAuthStore: () => ({ isAuthenticated: true, generation: 1, requestSignal: new AbortController().signal })
}))
vi.mock('@/features/observability/views/ConversationsView.vue', () => ({ default: () => null }))
vi.mock('@/shared/ui/select/Select.vue', () => ({ default: () => null }))
vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: (props: { modelValue: boolean; message: string }) =>
    props.modelValue ? h('div', { role: 'dialog' }, props.message) : null
}))

const session: LocalSession = {
  agent: 'codex',
  key: 'example',
  id: 'session-example',
  title: '示例会话',
  project: '示例项目',
  summary: '摘要',
  updated: 0,
  source: 'example.jsonl'
}
const listing: HistoryListing = {
  sessions: [session],
  sources: [],
  projects: { 示例项目: 1 },
  counts: { claude: 3, codex: 1 },
  total: 1,
  offset: 0,
  limit: 50
}
const page: HistoryPage = {
  session,
  revision: 'initial',
  notices: [],
  offset: 0,
  total: 4,
  turns: [
    { index: 0, title: '第一轮' },
    { index: 3, title: '第二轮 Beta', time: 123000 }
  ],
  messages: [
    { id: '1', role: 'user', blocks: [{ kind: 'text', text: '第一轮' }] },
    {
      id: '2',
      role: 'assistant',
      blocks: [
        { kind: 'text', text: '回复' },
        { kind: 'tool_call', text: '{"path":"example.txt"}', name: 'Read' }
      ],
      usage: { input: 12345, cost: 0.004234 }
    },
    { id: '3', role: 'tool', blocks: [{ kind: 'tool_result', text: '工具输出' }] },
    { id: '4', role: 'user', blocks: [{ kind: 'text', text: '第二轮 Beta' }] }
  ]
}

let app: App
let root: HTMLElement
async function settle() {
  await nextTick()
  await Promise.resolve()
  await nextTick()
}
function getElement<T extends HTMLElement = HTMLElement>(selector: string) {
  const element = root.querySelector<T>(selector)
  if (!element) throw new Error(`找不到 ${selector}`)
  return element
}
async function click(label: string) {
  const button = [...root.querySelectorAll('button')].find(
    item => item.getAttribute('aria-label') === label || item.textContent?.trim() === label
  )
  if (!button) throw new Error(`找不到按钮 ${label}`)
  button.click()
  await settle()
}
async function input(label: string, value: string) {
  const field = getElement<HTMLInputElement>(`input[aria-label="${label}"]`)
  field.value = value
  field.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
}
beforeEach(async () => {
  vi.useFakeTimers()
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.spyOn(localHistory, 'list').mockResolvedValue(listing)
  vi.spyOn(localHistory, 'messages').mockResolvedValue(page)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: ConversationWorkspace }]
  })
  await router.push('/?tab=codex')
  await router.isReady()
  root = document.createElement('div')
  document.body.append(root)
  app = createApp(RouterView)
  app.use(router)
  app.mount(root)
  await settle()
})
afterEach(() => {
  app.unmount()
  root.remove()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('本机会话列表', () => {
  it('列表和详情每十秒只刷新可见的一层', async () => {
    const calls = vi.mocked(localHistory.list).mock.calls.length
    await vi.advanceTimersByTimeAsync(9999)
    expect(localHistory.list).toHaveBeenCalledTimes(calls)
    await vi.advanceTimersByTimeAsync(1)
    expect(localHistory.list).toHaveBeenCalledTimes(calls + 1)
    await click('阅读')
    expect(localHistory.messages).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(10000)
    expect(localHistory.list).toHaveBeenCalledTimes(calls + 1)
    expect(localHistory.messages).toHaveBeenCalledTimes(2)
  })

  it('防抖与提交搜索都保留当前来源，进入阅读器后隐藏全局搜索', async () => {
    await input('搜索全部本机会话', '示例')
    await vi.advanceTimersByTimeAsync(350)
    expect(getElement('[role="tab"][aria-selected="true"]').textContent).toContain('Codex')
    expect(getElement('#conversations-claude-tab').textContent).toContain('3')
    await click('搜索本机')
    expect(getElement('[role="tab"][aria-selected="true"]').textContent).toContain('Codex')
    await click('阅读')
    expect(root.querySelector('input[aria-label="搜索全部本机会话"]')).toBeNull()
    expect(getElement('input[aria-label="在此会话中查找"]')).toBeTruthy()
  })

  it('进入阅读器后忽略迟到的跨来源搜索结果', async () => {
    let complete!: (listing: HistoryListing) => void
    const response = new Promise<HistoryListing>(resolve => {
      complete = resolve
    })
    vi.mocked(localHistory.list).mockReturnValueOnce(response)
    await input('搜索全部本机会话', '尚未返回')
    await click('搜索本机')
    await click('阅读')
    complete(listing)
    await settle()
    expect(root.querySelector('[data-history-reader]')).toBeTruthy()
    expect(root.querySelector('input[aria-label="搜索全部本机会话"]')).toBeNull()
  })

  it('确认框展示删除预览和前六项目标，未确认不删除', async () => {
    const targets = Array.from({ length: 8 }, (_, index) => `文件-${index + 1}`)
    vi.spyOn(localHistory, 'previewDelete').mockResolvedValue({
      token: 'preview',
      message: '将永久删除会话与附件',
      targets
    })
    const remove = vi.spyOn(localHistory, 'remove')
    await click('删除')
    const message = getElement('[role="dialog"]').textContent
    expect(message).toContain('将永久删除会话与附件')
    for (const target of targets.slice(0, 6)) expect(message).toContain(target)
    expect(message).not.toContain('文件-7')
    expect(message).toContain('共 8 项')
    expect(remove).not.toHaveBeenCalled()
  })
})

describe('阅读模式和目录', () => {
  it('筛选目录保留原序号，点击后只标记当前轮且保持对话模式', async () => {
    await click('阅读')
    await click('对话')
    await input('筛选目录', ' beta ')
    expect(root.querySelectorAll('aside button[title="第一轮"]')).toHaveLength(0)
    const entry = getElement('aside button[title="第二轮 Beta"]')
    expect(entry.textContent?.trim().startsWith('2')).toBe(true)
    entry.click()
    await settle()
    await input('筛选目录', '')
    expect(root.querySelectorAll('aside [aria-current="location"]')).toHaveLength(1)
    expect(getElement('aside [aria-current="location"]').title).toBe('第二轮 Beta')
    expect(getElement('[aria-label="阅读模式"] [aria-pressed="true"]').textContent).toBe('对话')
    expect(root.querySelector('[data-message-index="2"]')).toBeNull()
  })

  it('随滚动切换唯一高亮项，跨页可回溯到上一页的用户轮次', async () => {
    await click('阅读')
    const reader = getElement('[data-history-reader]')
    vi.spyOn(reader, 'getBoundingClientRect').mockReturnValue(new window.DOMRect(0, 0, 300, 200))
    let scroll = 0
    for (const item of root.querySelectorAll<HTMLElement>('[data-message-index]')) {
      vi.spyOn(item, 'getBoundingClientRect').mockImplementation(
        () => new window.DOMRect(0, Number(item.dataset.messageIndex) * 50 - scroll, 300, 50)
      )
    }
    reader.dispatchEvent(new Event('scroll'))
    await settle()
    expect(getElement('aside [aria-current="location"]').title).toBe('第一轮')
    scroll = 145
    reader.dispatchEvent(new Event('scroll'))
    await settle()
    expect(root.querySelectorAll('aside [aria-current="location"]')).toHaveLength(1)
    expect(getElement('aside [aria-current="location"]').title).toBe('第二轮 Beta')
    expect(turnAt(page.turns, 60)).toBe(3)
  })

  it('改动为空时提供返回全部的操作，工具块可独立或批量展开', async () => {
    await click('阅读')
    await click('改动')
    expect(root.textContent).toContain('本页没有符合当前模式的内容')
    await click('切换为全部')
    expect(root.textContent).toContain('12,345')
    expect(root.textContent).toContain('$0.0042')
    expect(root.textContent).toContain('example.txt')
    expect(root.textContent).not.toContain('工具输出')
    await click('展开全部折叠块')
    expect(root.textContent).toContain('工具输出')
    getElement('[data-message-index="2"] [aria-expanded="true"]').click()
    await settle()
    expect(root.textContent).not.toContain('工具输出')
    expect(root.querySelector('[data-message-index="1"] [aria-expanded="true"]')).toBeTruthy()
    await click('收起全部折叠块')
    expect(root.querySelector('[data-message-index] [aria-expanded="true"]')).toBeNull()
  })

  it('对话模式的查找命中同一消息内的隐藏工具参数时展示全部', async () => {
    vi.spyOn(localHistory, 'search').mockResolvedValue({
      revision: page.revision,
      truncated: false,
      matches: [{ index: 1, block: 1, offset: 9, length: 7, title: 'example' }]
    })
    await click('阅读')
    await click('对话')
    await input('在此会话中查找', 'example')
    await click('查找')
    await settle()
    expect(getElement('[aria-label="阅读模式"] [aria-pressed="true"]').textContent).toBe('全部')
    expect(getElement('[data-history-hit]').textContent).toBe('example')
  })

  it.each([
    { total: 60, atBottom: false },
    { total: 61, atBottom: true }
  ])('共 $total 条时打开对应的阅读位置', async ({ total, atBottom }) => {
    vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(1200)
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(400)
    const messages = Array.from({ length: 60 }, (_, index) => ({
      id: String(index),
      role: 'assistant',
      blocks: [{ kind: 'text', text: '回复' }]
    }))
    vi.mocked(localHistory.messages).mockResolvedValue({
      ...page,
      offset: total - messages.length,
      total,
      messages,
      turns: []
    })
    await click('阅读')
    await settle()
    expect(localHistory.messages).toHaveBeenCalledWith(session.key, -1, expect.any(AbortSignal))
    const reader = getElement('[data-history-reader]')
    expect(reader.scrollTop).toBe(atBottom ? reader.scrollHeight - reader.clientHeight : 0)
  })

  it('切换到其他页的目录项时保持对话模式，并使用完整记录中的消息序号', async () => {
    const turns = [...page.turns, { index: 60, title: '最后一轮' }]
    vi.mocked(localHistory.messages)
      .mockResolvedValueOnce({
        ...page,
        total: 61,
        offset: 1,
        turns,
        messages: Array.from({ length: 60 }, (_, index) => ({
          id: String(index + 1),
          role: 'user',
          blocks: [{ kind: 'text', text: '用户消息' }]
        }))
      })
      .mockResolvedValueOnce({ ...page, total: 61, turns })
    await click('阅读')
    await click('对话')
    getElement('aside button[title="第一轮"]').click()
    await settle()
    await settle()
    expect(getElement('[aria-label="阅读模式"] [aria-pressed="true"]').textContent).toBe('对话')
    expect(getElement('[data-message-index="0"]').textContent).toContain('第一轮')
    expect(getElement('aside [aria-current="location"]').title).toBe('第一轮')
  })

  it.each([
    [false, true, 39, true],
    [false, true, 40, false],
    [true, true, 79, true],
    [true, true, 80, false],
    [true, false, 0, false]
  ] as const)('跟随状态 %s、末页 %s、距底部 %i 时更新为 %s', (previous, isLast, gap, expected) => {
    expect(followingAtBottom(previous, isLast, gap)).toBe(expected)
  })
})
