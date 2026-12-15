// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import { createPinia } from 'pinia'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import type { AISearch, AISearchResult } from '@/types/ai'

// 只替换网络调用，保留输入框、模式切换和父组件的双向绑定。
vi.mock('@/shared/services/searchLibrary', () => ({ searchLibrary: { refresh: async () => ({ ok: true }) } }))

it('只提供智能搜索与关键词，智能搜索不满 10 条自动 AI 补充，失败保留初筛，清空恢复完整列表', async () => {
  const items = [
    { id: 'item-1', title: '绘图助手', content: '文档' },
    { id: 'item-2', title: '视频工具', content: '文档' }
  ]
  const selected = ref<string[] | null>(null)
  let failExpand = false
  const searcher = vi.fn<AISearch>(async (request): Promise<AISearchResult> => {
    if (request.mode === 'keyword') {
      return { selectedIds: ['item-1'], docCount: 1, answer: '关键词 · 匹配 1 条记录', reasons: {} }
    }
    if (request.mode === 'expand') {
      if (failExpand) throw new Error('模型不可用')
      return {
        selectedIds: ['item-1', 'item-2'],
        docCount: 2,
        answer: '智能搜索 · 匹配 2 条记录（AI 补充 1 条）',
        reasons: { 'item-2': '支持剪辑视频' }
      }
    }
    return {
      selectedIds: ['item-1'],
      docCount: 1,
      canExpand: true,
      answer: '全文初筛 · 匹配 1 条记录',
      reasons: {},
      semantic: false
    }
  })
  const host = document.createElement('div')
  const app = createApp({
    render: () =>
      h(AISearchPanel, {
        scope: 'Skills',
        items,
        searcher,
        selectedIds: selected.value,
        'onUpdate:selectedIds': (ids: string[] | null) => {
          selected.value = ids
        }
      })
  })
  app.use(createPinia())
  app.mount(host)
  const buttonTexts = () => Array.from(host.querySelectorAll('button')).map(b => b.textContent?.trim())
  const click = (text: string) =>
    Array.from(host.querySelectorAll('button'))
      .find(b => b.textContent?.trim() === text)!
      .click()
  try {
    expect(buttonTexts()).toContain('智能搜索')
    expect(buttonTexts()).toContain('关键词')
    expect(buttonTexts()).not.toContain('深度搜索')

    const input = host.querySelector('input')!
    input.value = '我想剪视频'
    input.dispatchEvent(new Event('input'))
    await nextTick()
    click('搜索')
    await vi.waitFor(() => expect(selected.value).toEqual(['item-1', 'item-2']))
    expect(searcher).toHaveBeenCalledTimes(2)
    expect(searcher.mock.calls[0]?.[0]).toMatchObject({ mode: 'smart', localOnly: false })
    expect(searcher.mock.calls[1]?.[0]).toMatchObject({ mode: 'expand', candidates: ['item-1'] })
    expect(host.textContent).toContain('支持剪辑视频')

    failExpand = true
    click('搜索')
    await vi.waitFor(() => expect(host.textContent).toContain('已保留初步结果。模型不可用'))
    expect(selected.value).toEqual(['item-1'])

    click('关键词')
    await vi.waitFor(() =>
      expect(searcher.mock.calls[searcher.mock.calls.length - 1]?.[0]).toMatchObject({ mode: 'keyword' })
    )

    host.querySelector<HTMLButtonElement>('[aria-label="清空"]')!.click()
    await nextTick()
    expect(selected.value).toBeNull()
  } finally {
    app.unmount()
  }
})
