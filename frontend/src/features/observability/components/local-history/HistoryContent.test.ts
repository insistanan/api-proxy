// @vitest-environment jsdom
import { createApp, nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import HistoryContent from '@/features/observability/components/local-history/HistoryContent.vue'

const { content } = vi.hoisted(() => ({ content: vi.fn() }))
vi.mock('@/features/observability/services/local-history', () => ({ localHistory: { content } }))
const cleanups: Array<() => void> = []
afterEach(() => { cleanups.splice(0).forEach(cleanup => cleanup()); content.mockReset(); vi.restoreAllMocks() })

describe('会话搜索正文定位', () => {
  it('命中截断正文之外时读取附近原文，展开折叠工具并高亮正确字符', async () => {
    const scroll = vi.fn()
    const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollIntoView')
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: scroll })
    cleanups.push(() => { if (original) Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', original); else Reflect.deleteProperty(HTMLElement.prototype, 'scrollIntoView') })
    content.mockResolvedValue({ text: '前'.repeat(2000) + 'Do not stop' + '<script>unsafe</script>', total: 5100 })
    const root = document.createElement('div'); document.body.append(root)
    const app = createApp(HistoryContent, { sessionKey: 's', revision: 'r', message: 9, index: 1, block: { kind: 'tool_result', text: '前'.repeat(4000), more: true }, hit: { index: 9, block: 1, offset: 5000, length: 11, title: '' } })
    app.mount(root); cleanups.push(() => { app.unmount(); root.remove() })
    await vi.waitFor(() => expect(root.querySelector('mark')?.textContent).toBe('Do not stop'))
    await nextTick()
    expect(content.mock.calls[0]?.slice(0, 5)).toEqual(['s', 'r', 9, 1, 3000])
    expect(root.querySelector('details')).toBeNull()
    expect(root.querySelector('script')).toBeNull()
    expect(scroll).toHaveBeenCalled()
  })
})
