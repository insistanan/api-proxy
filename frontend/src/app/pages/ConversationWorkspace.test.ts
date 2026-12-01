// @vitest-environment jsdom
import { createApp, nextTick } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ConversationWorkspace from '@/app/pages/ConversationWorkspace.vue'

const { list } = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('@/features/observability/services/local-history', () => ({ localHistory: { list } }))
vi.mock('@/features/observability/views/ConversationsView.vue', () => ({ default: { template: '<div>网关视图</div>' } }))
vi.mock('@/features/observability/components/local-history/LocalHistoryPanel.vue', () => ({ default: { props: ['agent', 'globalQuery'], template: '<div data-local-panel>{{ agent }}:{{ globalQuery }}</div>' } }))

const cleanups: Array<() => void> = []
afterEach(() => { cleanups.splice(0).forEach(cleanup => cleanup()); list.mockReset(); vi.useRealTimers() })

async function mountWorkspace() {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/conversations', component: ConversationWorkspace }] })
  await router.push('/conversations'); await router.isReady()
  const root = document.createElement('div'); document.body.append(root)
  const app = createApp(ConversationWorkspace); app.use(createPinia()); app.use(router); app.mount(root)
  cleanups.push(() => { app.unmount(); root.remove() })
  return { root, router }
}

describe('跨智能体搜索入口', () => {
  it('从网关页即可搜索全部来源，角标展示总数并优先切换 Claude', async () => {
    list.mockResolvedValue({ counts: { claude: 2, codex: 1118, opencode: 0, pi: 1, dsh: 0 }, sources: [], sessions: [], total: 1121 })
    const { root, router } = await mountWorkspace()
    const input = root.querySelector('input')!
    input.value = '修复'; input.dispatchEvent(new Event('input', { bubbles: true })); await nextTick()
    root.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await vi.waitFor(() => expect(router.currentRoute.value.query.tab).toBe('claude'))
    expect(list.mock.calls[0]?.[0]).toBe('')
    expect(root.querySelector('#conversations-codex-tab')?.textContent).toContain('1118')
    expect(root.querySelector('[data-local-panel]')?.textContent).toBe('claude:修复')
  })

  it('Claude 无匹配时选择下一来源，迟到的旧搜索不能覆盖新搜索', async () => {
    let finishOld: ((value: unknown) => void) | undefined
    list.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve }))
      .mockResolvedValueOnce({ counts: { claude: 0, codex: 3 }, sources: [], sessions: [], total: 3 })
    const { root, router } = await mountWorkspace()
    const input = root.querySelector('input')!
    const submit = async (text: string) => { input.value = text; input.dispatchEvent(new Event('input', { bubbles: true })); await nextTick(); root.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) }
    await submit('旧搜索'); await submit('新搜索')
    await vi.waitFor(() => expect(router.currentRoute.value.query.tab).toBe('codex'))
    finishOld?.({ counts: { claude: 9 }, sources: [], sessions: [], total: 9 }); await nextTick(); await nextTick()
    expect(router.currentRoute.value.query.tab).toBe('codex')
    expect(root.querySelector('[data-local-panel]')?.textContent).toBe('codex:新搜索')
  })
})
