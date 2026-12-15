// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type Component } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import PromptEditDialog from '@/features/extensions/prompts/components/PromptEditDialog.vue'
import PromptImportDialog from '@/features/extensions/prompts/components/PromptImportDialog.vue'
import PromptShareDialog from '@/features/extensions/prompts/components/PromptShareDialog.vue'
import { usePromptLibraryStore } from '@/features/extensions/prompts/stores/promptLibrary'
import { promptsApi } from '@/api/prompts'
import { packageJson } from '@/features/extensions/prompts/utils/promptShare'
import { ApiError } from '@/shared/services/http'

vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: {
    props: ['modelValue', 'confirm'],
    emits: ['confirm'],
    template:
      '<div v-if="modelValue"><slot /><slot name="actions"><button v-if="confirm" :disabled="confirm.disabled || confirm.loading" @click="$emit(\'confirm\')">{{ confirm.text }}</button></slot></div>'
  }
}))
const cleanups: (() => void)[] = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
  vi.restoreAllMocks()
})
const settle = async () => {
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
}
async function mount(component: Component, props: Record<string, unknown> = {}) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const pinia = createPinia()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: { render: () => h(component, { modelValue: true, ...props }) } }]
  })
  await router.push('/')
  await router.isReady()
  const app = createApp({ render: () => h(RouterView) })
  app.use(pinia)
  app.use(router)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    host.remove()
  })
  await settle()
  return { host, store: usePromptLibraryStore(pinia) }
}
function input(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
  element.value = value
  element.dispatchEvent(new Event('input', { bubbles: true }))
}
function button(host: HTMLElement, text: string) {
  return [...host.querySelectorAll('button')].find(item => item.textContent?.includes(text))!
}
const original = {
  id: 'one',
  title: '审查',
  content: '原正文',
  tags: ['Go'],
  pinned: false,
  createdAt: 100,
  updatedAt: 100
}

describe('提示词编辑和导入交互', () => {
  it('保存冲突时保留编辑草稿且不修改已保存条目', async () => {
    const update = vi.spyOn(promptsApi, 'update').mockRejectedValue(new ApiError('提示词已被修改', 409))
    const { host, store } = await mount(PromptEditDialog, { entry: original })
    store.upsert(original)
    input(host.querySelector('textarea')!, '我的新正文')
    await nextTick()
    button(host, '保存提示词').click()
    await settle()
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ updatedAt: 100, content: '我的新正文' }))
    expect(host.querySelector('textarea')!.value).toBe('我的新正文')
    expect(host.textContent).toContain('提示词已被修改')
    expect(store.entries[0].content).toBe('原正文')
  })
  it('导入先预览不写入，保留标签并追加统一标签后批量提交', async () => {
    const added = { ...original, id: 'new', title: '新条目', content: '正文', tags: ['Go', '来自朋友'] }
    const importing = vi.spyOn(promptsApi, 'import').mockResolvedValue({ entries: [added], added: 1, skipped: 0 })
    const { host, store } = await mount(PromptImportDialog)
    store.upsert(original)
    input(host.querySelector('textarea')!, packageJson([original, { title: '新条目', content: '正文', tags: ['Go'] }]))
    await nextTick()
    button(host, '预览导入').click()
    await settle()
    expect(importing).not.toHaveBeenCalled()
    expect(host.textContent).toContain('已存在')
    expect(host.querySelectorAll('input[type="checkbox"]:checked')).toHaveLength(1)
    input(host.querySelector('input:not([type="checkbox"])')!, '来自朋友')
    await nextTick()
    button(host, '导入 1 条').click()
    await settle()
    expect(importing).toHaveBeenCalledWith([{ title: '新条目', content: '正文', tags: ['Go', '来自朋友'] }])
    expect(store.entries).toHaveLength(2)
  })
  it('选文件后粘贴文本会清空文件并解析新文本', async () => {
    const { host } = await mount(PromptImportDialog)
    const fileInput = host.querySelector<HTMLInputElement>('input[type="file"]')!
    Object.defineProperty(fileInput, 'files', { value: [new File(['invalid'], 'old.json')] })
    fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    await nextTick()
    input(host.querySelector('textarea')!, packageJson([{ title: '文本来源', content: '新正文', tags: [] }]))
    await nextTick()
    expect(host.querySelector('input[type="file"]')).not.toBe(fileInput)
    button(host, '预览导入').click()
    await settle()
    expect(host.textContent).toContain('文本来源')
    expect(host.textContent).toContain('新正文')
    expect(host.querySelector('textarea')).toBeNull()
  })
  it('标题允许 200 个 emoji，超过 200 个 Unicode 字符时阻止保存', async () => {
    const saved = { ...original, title: '🌲'.repeat(200) }
    const create = vi.spyOn(promptsApi, 'create').mockResolvedValue(saved)
    const { host } = await mount(PromptEditDialog, { entry: null })
    const title = host.querySelector<HTMLInputElement>('input:not([type="checkbox"])')!
    expect(title.hasAttribute('maxlength')).toBe(false)
    input(title, '🌲'.repeat(201))
    input(host.querySelector('textarea')!, '正文')
    await nextTick()
    expect(button(host, '保存提示词').disabled).toBe(true)
    input(title, '🌲'.repeat(200))
    await nextTick()
    expect(button(host, '保存提示词').disabled).toBe(false)
    button(host, '保存提示词').click()
    await settle()
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ title: '🌲'.repeat(200) }))
  })
  it('浏览器没有压缩能力时仍可下载 JSON 文件', async () => {
    vi.stubGlobal('CompressionStream', undefined)
    cleanups.push(() => vi.unstubAllGlobals())
    const { host } = await mount(PromptShareDialog, { prompts: [original] })
    expect(host.textContent).toContain('请使用下载文件')
    expect(button(host, '下载 JSON 文件').disabled).toBe(false)
    expect(button(host, '复制分享码').disabled).toBe(true)
  })
})
