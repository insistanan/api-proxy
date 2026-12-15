// @vitest-environment jsdom
import { createApp, h, reactive } from 'vue'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'

vi.mock('@/shared/components/overlay/ConfirmDialog.vue', () => ({
  default: {
    props: ['modelValue', 'message'],
    emits: ['confirm', 'update:modelValue'],
    template:
      '<div v-if="modelValue"><span>{{ message }}</span><button data-accept @click="$emit(\'confirm\')">确认</button><button data-cancel @click="$emit(\'update:modelValue\', false)">取消</button></div>'
  }
}))

const cleanups: Array<() => void> = []
afterEach(() => {
  cleanups.splice(0).forEach(cleanup => cleanup())
})

async function mountGuard() {
  const props = reactive({ dirty: true, busy: false, guardUpdates: true })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/skills', component: { setup: () => () => h(DraftGuard, props) } }]
  })
  await router.push('/skills?tab=mcp')
  await router.isReady()
  const root = document.createElement('div')
  document.body.append(root)
  const app = createApp({ render: () => h(RouterView) })
  app.use(router)
  app.mount(root)
  cleanups.push(() => {
    app.unmount()
    root.remove()
  })
  return { root, router, props }
}

describe('工作区 Tab 草稿保护', () => {
  it('仅改变查询参数也必须确认，取消保留当前 Tab，确认后才切换', async () => {
    const { root, router } = await mountGuard()
    const canceled = router.replace('/skills?tab=skills')
    await vi.waitFor(() => expect(root.querySelector('[data-cancel]')).not.toBeNull())
    expect(router.currentRoute.value.query.tab).toBe('mcp')
    root.querySelector<HTMLElement>('[data-cancel]')!.click()
    await canceled
    expect(router.currentRoute.value.query.tab).toBe('mcp')

    const accepted = router.replace('/skills?tab=plugins')
    await vi.waitFor(() => expect(root.querySelector('[data-accept]')).not.toBeNull())
    root.querySelector<HTMLElement>('[data-accept]')!.click()
    await accepted
    expect(router.currentRoute.value.query.tab).toBe('plugins')
  })

  it('写入期间阻止 Tab 切换，完成后无草稿时直接放行', async () => {
    const { router, props } = await mountGuard()
    props.busy = true
    await router.replace('/skills?tab=plugins')
    expect(router.currentRoute.value.query.tab).toBe('mcp')
    props.busy = false
    props.dirty = false
    await router.replace('/skills?tab=plugins')
    expect(router.currentRoute.value.query.tab).toBe('plugins')
  })
})
