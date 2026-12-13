// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { createApp, h, nextTick, ref } from 'vue'
import { createPinia } from 'pinia'
import AISearchPanel from '@/shared/components/ai/AISearchPanel.vue'
import type { AISearch } from '@/types/ai'

// 只替换网络调用，保留输入框、模式切换和父组件的双向绑定。
vi.mock('@/shared/services/searchLibrary', () => ({ searchLibrary: { refresh: async () => ({ ok: true }) } }))

it('无向量时只查全文，精排失败保留候选，清空后恢复完整列表', async () => {
  const items = [{ id: 'item', title: '检索', content: '文档' }]
  const selected = ref<string[] | null>(null)
  const searcher = vi.fn<AISearch>(async request => {
    if (request.mode === 'deep') throw new Error('模型不可用')
    return { selectedIds: ['item'], answer: '全文索引', reasons: {}, semantic: false }
  })
  const host = document.createElement('div')
  const app = createApp({ render: () => h(AISearchPanel, {
    scope: 'Skills', items, searcher, selectedIds: selected.value,
    'onUpdate:selectedIds': (ids: string[] | null) => { selected.value = ids }
  }) })
  app.use(createPinia())
  app.mount(host)
  const click = (text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === text)!.click()
  try {
    const input = host.querySelector('input')!
    input.value = '检索'
    input.dispatchEvent(new Event('input'))
    await nextTick()
    click('搜索')
    await vi.waitFor(() => expect(selected.value).toEqual(['item']))
    expect(searcher).toHaveBeenCalledTimes(1)
    click('深度搜索')
    await nextTick()
    expect(searcher).toHaveBeenCalledTimes(1)
    click('搜索')
    await vi.waitFor(() => expect(host.textContent).toContain('已保留初步结果。模型不可用'))
    expect(searcher.mock.calls[searcher.mock.calls.length - 1]?.[0]).toMatchObject({ mode: 'deep', candidates: ['item'] })
    expect(selected.value).toEqual(['item'])
    host.querySelector<HTMLButtonElement>('[aria-label="清空"]')!.click()
    await nextTick()
    expect(selected.value).toBeNull()
  } finally { app.unmount() }
})
