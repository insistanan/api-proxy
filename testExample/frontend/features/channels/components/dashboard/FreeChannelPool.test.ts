// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import FreeChannelPool from '@/features/channels/components/dashboard/FreeChannelPool.vue'

const cleanups: Array<() => void> = []
const initialConfig = { kilo: { enabled: true, models: ['vendor/model'], maxBranchConcurrency: 3 } }
beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
})
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function mountPool() {
  const root = document.createElement('div')
  const app = createApp({ render: () => h(FreeChannelPool) })
  app.use(createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div />' } }] }))
  app.mount(root)
  cleanups.push(() => app.unmount())
  return root
}
function button(root: HTMLElement, text: string) {
  const found = [...root.querySelectorAll('button')].find(item => item.textContent?.includes(text))
  if (!found) throw new Error(`未找到按钮：${text}`)
  return found
}

describe('免费池首次使用引导', () => {
  it('首次自动展开，手动关闭后同浏览器后续进入不再提示', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify(initialConfig))))
    )
    const root = mountPool()
    await vi.waitFor(() => expect(root.textContent).toContain('free/vendor/model'))
    expect(root.querySelector('[aria-label="首次使用免费池指引"]')).not.toBeNull()
    expect(root.textContent).toContain('Kilo 免费模型使用说明')
    expect(root.querySelector('.free-pool-toggle')?.getAttribute('aria-expanded')).toBe('true')
    button(root, '知道了').click()
    await nextTick()
    expect(root.querySelector('[aria-label="首次使用免费池指引"]')).toBeNull()
    const next = mountPool()
    await nextTick()
    expect(next.querySelector('[aria-label="首次使用免费池指引"]')).toBeNull()
  })

  it('刷新失败保留模型清单与引导，显示可重试错误', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(initialConfig)))
      .mockResolvedValueOnce(new Response('{"error":"上游不可用"}', { status: 502 }))
    vi.stubGlobal('fetch', fetch)
    const root = mountPool()
    await vi.waitFor(() => expect(root.textContent).toContain('free/vendor/model'))
    button(root, '刷新模型列表').click()
    await vi.waitFor(() => expect(root.textContent).toContain('上游不可用'))
    expect(root.textContent).toContain('free/vendor/model')
    expect(root.querySelector('[aria-label="首次使用免费池指引"]')).not.toBeNull()
    expect(fetch.mock.calls[1][0]).toBe('/api/free-channels/kilo/models/sync')
  })
})
