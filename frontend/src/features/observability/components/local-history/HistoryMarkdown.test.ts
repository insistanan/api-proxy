// @vitest-environment jsdom
import { createApp, h, nextTick } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'
import HistoryMarkdown from '@/features/observability/components/local-history/HistoryMarkdown.vue'

const cleanups: Array<() => void> = []
afterEach(() => { for (const cleanup of cleanups.splice(0)) cleanup() })

function mount(text: string) {
  const root = document.createElement('div')
  document.body.append(root)
  const app = createApp({ render: () => h(HistoryMarkdown, { text }) })
  cleanups.push(() => { app.unmount(); root.remove() })
  app.mount(root)
  return root
}

describe('本机会话 Markdown', () => {
  it('只渲染文本节点，危险 HTML 与链接不能生成可执行节点', async () => {
    const root = mount('<script>danger()</script>\n\n<img src=x onerror=danger()>\n\n[危险](javascript:danger) [文档](https://example.test/docs)\n\n```html\n<img onerror=danger()>\n```')
    await nextTick()
    expect(root.querySelector('script, img')).toBeNull()
    expect(root.querySelectorAll('a')).toHaveLength(1)
    expect(root.querySelector('a')?.getAttribute('href')).toBe('https://example.test/docs')
    expect(root.querySelector('pre code')?.textContent).toBe('<img onerror=danger()>')
    expect(root.textContent).toContain('<script>danger()</script>')
  })
  it('围栏后带正文的行不会提前关闭代码块', async () => {
    const root = mount('```text\nfirst\n```still code\nlast\n````')
    await nextTick()
    expect(root.querySelector('pre code')?.textContent).toBe('first\n```still code\nlast')
  })
})
