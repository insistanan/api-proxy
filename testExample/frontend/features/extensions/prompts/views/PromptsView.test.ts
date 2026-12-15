// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import PromptsView from '@/features/extensions/prompts/views/PromptsView.vue'
import { usePromptLibraryStore } from '@/features/extensions/prompts/stores/promptLibrary'
import { promptsApi } from '@/api/prompts'
import type { PromptSnippet } from '@/types/prompt-library'

const { showToast } = vi.hoisted(() => ({ showToast: vi.fn() }))
vi.mock('@/shared/composables/useToast', () => ({ useToast: () => ({ showToast }) }))
// 列表用例保留真实卡片与按钮，只隔离第三方浮层和无关的联网检索。
vi.mock('@/shared/ui/overlay/Tooltip.vue', () => ({ default: { template: '<slot name="activator" />' } }))
vi.mock('@/shared/components/ai/AISearchPanel.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/extensions/prompts/components/PromptShareDialog.vue', () => ({
  default: { props: ['prompts'], template: '<div data-share>分享 {{ prompts.length }} 条</div>' }
}))
vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: {
    props: ['modelValue', 'message'],
    emits: ['confirm', 'update:modelValue'],
    template:
      '<div v-if="modelValue" data-confirm>{{ message }}<button data-confirm-delete @click="$emit(\'confirm\')">确认删除</button></div>'
  }
}))
const cleanups: (() => void)[] = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
  showToast.mockClear()
})
const settle = async () => {
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}
const entry = (id: number): PromptSnippet => ({
  id: String(id),
  title: `提示词 ${id}`,
  content: '正文',
  tags: [],
  pinned: false,
  createdAt: id,
  updatedAt: id
})
async function mount() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const pinia = createPinia()
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: PromptsView }] })
  await router.push('/')
  await router.isReady()
  const app = createApp({ render: () => h(RouterView) })
  app.use(pinia)
  app.use(router)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    disposePinia(pinia)
    setActivePinia(undefined)
    host.remove()
  })
  await settle()
  return { host, store: usePromptLibraryStore(pinia) }
}
function button(host: HTMLElement, text: string) {
  const found = [...host.querySelectorAll('button')].find(
    item => item.textContent?.trim() === text || item.getAttribute('aria-label')?.startsWith(text)
  )
  if (!found)
    throw new Error(
      `未找到按钮「${text}」：${[...host.querySelectorAll('button')].map(item => `${item.textContent?.trim()} [${item.getAttribute('aria-label')}]`).join('; ')}`
    )
  return found
}

describe('提示词库列表操作', () => {
  it('空列表禁用导出，选中当前结果后分享所选并可清空选择', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue([])
    const { host, store } = await mount()
    expect(button(host, '导出全部').disabled).toBe(true)
    store.upsert(entry(1))
    store.upsert(entry(2))
    await nextTick()
    expect(button(host, '导出全部').disabled).toBe(false)
    button(host, '全选当前结果').click()
    await nextTick()
    expect(host.querySelectorAll('article input:checked')).toHaveLength(2)
    button(host, '分享所选').click()
    await nextTick()
    expect(host.querySelector('[data-share]')?.textContent).toContain('分享 2 条')
    button(host, '清空选择').click()
    await nextTick()
    expect(host.querySelectorAll('article input:checked')).toHaveLength(0)
    expect(
      [...host.querySelectorAll('button')].find(item => item.getAttribute('aria-label')?.startsWith('分享所选'))
    ).toBeUndefined()
  })
  it('置顶成功后更新列表；删除必须先确认，再提交修订并移除条目', async () => {
    const original = entry(1)
    vi.spyOn(promptsApi, 'list').mockResolvedValue([original])
    const update = vi.spyOn(promptsApi, 'update').mockResolvedValue({ ...original, pinned: true, updatedAt: 2 })
    const remove = vi.spyOn(promptsApi, 'remove').mockResolvedValue(null)
    const { host } = await mount()
    button(host, '优先展示').click()
    await settle()
    expect(update).toHaveBeenCalledWith({ ...original, pinned: true })
    expect(host.textContent).toContain('优先展示')
    expect(host.textContent).not.toContain('已置顶')
    button(host, '删除').click()
    await nextTick()
    expect(remove).not.toHaveBeenCalled()
    expect(host.querySelector('[data-confirm]')?.textContent).toContain('提示词 1')
    host.querySelector<HTMLButtonElement>('[data-confirm-delete]')!.click()
    await settle()
    expect(remove).toHaveBeenCalledWith(expect.objectContaining({ id: '1', updatedAt: 2 }))
    expect(host.querySelector('article')).toBeNull()
    expect(button(host, '导出全部').disabled).toBe(true)
  })
  it('多条优先展示共存并排在未标记之前', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue([
      { ...entry(1), pinned: true, updatedAt: 1 },
      { ...entry(2), pinned: true, updatedAt: 9 },
      { ...entry(3), pinned: true, updatedAt: 5 },
      entry(4)
    ])
    const { host } = await mount()
    const articles = [...host.querySelectorAll('article')]
    expect(articles).toHaveLength(4)
    // 卡片按列分桶渲染，DOM 顺序不代表排序；断言三条置顶都在未标记之前，顺序细节由 composable 用例覆盖。
    expect(articles.slice(0, 3).every(item => item.textContent?.includes('优先展示'))).toBe(true)
    expect(articles[3].textContent).not.toContain('优先展示')
    expect(articles[3].querySelector('h2')?.textContent?.trim()).toBe('提示词 4')
    expect(host.querySelectorAll('article span.text-primary')).toHaveLength(3)
  })
  it('多选后可统一替换标签并批量删除', async () => {
    const entries = [entry(1), entry(2)]
    vi.spyOn(promptsApi, 'list').mockResolvedValue(entries)
    const update = vi
      .spyOn(promptsApi, 'update')
      .mockImplementation(async value => ({ ...value, updatedAt: value.updatedAt + 1 }))
    const remove = vi.spyOn(promptsApi, 'remove').mockResolvedValue(null)
    const { host } = await mount()
    button(host, '全选当前结果').click()
    await settle()
    button(host, '修改标签').click()
    await settle()
    const input = document.body.querySelector<HTMLInputElement>('input[aria-label="标签（用中文或英文逗号分隔）"]')!
    input.value = '新标签，Go'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    button(document.body, '替换标签').click()
    await settle()
    expect(update).toHaveBeenCalledTimes(2)
    expect(host.querySelectorAll('article input:checked')).toHaveLength(0)
    button(host, '全选当前结果').click()
    await settle()
    button(host, '删除所选').click()
    await nextTick()
    expect(host.querySelector('[data-confirm]')?.textContent).toContain('2 条')
    host.querySelector<HTMLButtonElement>('[data-confirm-delete]')!.click()
    await settle()
    expect(remove).toHaveBeenCalledTimes(2)
    expect(host.querySelectorAll('article')).toHaveLength(0)
  })
  it('超过 200 条的全部导出和选中分享均提示分批且不打开空弹窗', async () => {
    vi.spyOn(promptsApi, 'list').mockResolvedValue(Array.from({ length: 201 }, (_, i) => entry(i)))
    const { host } = await mount()
    expect(host.querySelectorAll('article')).toHaveLength(24)
    button(host, '导出全部').click()
    await nextTick()
    expect(host.querySelector('[data-share]')).toBeNull()
    expect(showToast).toHaveBeenCalledWith(expect.stringContaining('分批'), 'info')
    button(host, '全选当前结果').click()
    await nextTick()
    button(host, '分享所选').click()
    await nextTick()
    expect(host.querySelector('[data-share]')).toBeNull()
    expect(showToast).toHaveBeenCalledTimes(2)
    button(host, '下一页').click()
    await nextTick()
    expect(host.querySelectorAll('article')).toHaveLength(24)
    expect(host.querySelector('article')?.textContent).toContain('提示词 176')
  })
  it('加载中和读取失败时禁用导出', async () => {
    let reject!: (reason: Error) => void
    vi.spyOn(promptsApi, 'list').mockImplementation(
      () =>
        new Promise((_, fail) => {
          reject = fail
        })
    )
    const { host, store } = await mount()
    store.upsert(entry(1))
    await nextTick()
    expect(button(host, '导出全部').disabled).toBe(true)
    reject(new Error('读取失败'))
    await settle()
    expect(host.textContent).toContain('读取失败')
    expect(button(host, '导出全部').disabled).toBe(true)
  })
})
