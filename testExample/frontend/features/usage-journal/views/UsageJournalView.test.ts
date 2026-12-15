// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import UsageJournalView from '@/features/usage-journal/views/UsageJournalView.vue'
import { ApiError } from '@/shared/services/http'
import { forestApi, useForest } from '@/features/usage-journal/forest/store'
import { useUsageJournal } from '@/features/usage-journal/store'
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: { props: ['modelValue'], template: '<div v-if="modelValue" data-dialog><slot /></div>' }
}))
vi.mock('@/features/usage-journal/forest/ForestPreview.vue', () => ({ default: { template: '<span />' } }))
vi.mock('@/shared/composables/useAutoRefresh', () => ({ useAutoRefresh: () => ({ start: vi.fn() }) }))
const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(fn => fn())
  vi.restoreAllMocks()
})
async function settle() {
  for (let i = 0; i < 20; i++) {
    await Promise.resolve()
    await nextTick()
  }
}
async function setup(error: Error, override?: typeof forestApi.event) {
  const pinia = createPinia()
  setActivePinia(pinia)
  vi.spyOn(useUsageJournal(), 'load').mockResolvedValue()
  vi.spyOn(useForest(), 'load').mockResolvedValue(undefined as never)
  const read = vi.spyOn(forestApi, 'event').mockRejectedValue(error)
  if (override) read.mockImplementation(override)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/usage-journal', component: UsageJournalView }]
  })
  await router.push('/usage-journal?event=old')
  await router.isReady()
  const host = document.createElement('div')
  document.body.append(host)
  const app = createApp({ render: () => h(RouterView) })
  app.use(pinia)
  app.use(router)
  app.mount(host)
  cleanups.push(() => {
    app.unmount()
    disposePinia(pinia)
    host.remove()
  })
  await settle()
  return { host, router, read }
}
describe('森林来信失效链接', () => {
  it('旧请求迟到的 404 不关闭后来打开的来信', async () => {
    let rejectOld!: (error: Error) => void
    const env = await setup(new Error('unused'), id =>
      id === 'old'
        ? new Promise((_, reject) => {
            rejectOld = reject
          })
        : Promise.reject(new ApiError('新来信服务失败', 503))
    )
    await env.router.replace('/usage-journal?event=new')
    await settle()
    rejectOld(new ApiError('旧来信不存在', 404))
    await settle()
    expect(env.router.currentRoute.value.query.event).toBe('new')
    expect(env.host.querySelector('[data-dialog]')?.textContent).toContain('新来信服务失败')
  })
  it('来信存在而关联树返回 404 时保留错误，不误关来信', async () => {
    vi.spyOn(forestApi, 'tree').mockRejectedValue(new ApiError('关联树不存在', 404))
    const env = await setup(
      new Error('unused'),
      async () => ({ treeId: 99 }) as Awaited<ReturnType<typeof forestApi.event>>
    )
    expect(env.router.currentRoute.value.query.event).toBe('old')
    expect(env.host.querySelector('[data-dialog]')?.textContent).toContain('关联树不存在')
  })
  it('仅 404 静默关闭并清掉 query，不反复请求', async () => {
    const env = await setup(new ApiError('来信已不存在', 404))
    expect(env.router.currentRoute.value.query.event).toBeUndefined()
    expect(env.host.querySelector('[data-dialog]')).toBeNull()
    expect(env.host.textContent).not.toContain('来信已不存在')
    expect(env.read).toHaveBeenCalledOnce()
  })
  it.each([new ApiError('服务暂不可用', 503), new Error('网络连接失败')])(
    '真实错误保留来信弹窗和失败原因：%s',
    async error => {
      const env = await setup(error)
      expect(env.router.currentRoute.value.query.event).toBe('old')
      expect(env.host.querySelector('[data-dialog]')?.textContent).toContain(error.message)
    }
  )
})
