// @vitest-environment jsdom
import { createApp, h, nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentFlowApi } from '@/api/agent-flow'
import ExecutionTask from '@/features/agentflow/components/ExecutionTask.vue'
import { executionGroups } from '@/features/agentflow/utils/execution'
import type { AgentStep } from '@/types/agent-flow'

// 模拟图片响应和弹窗容器，使用真实任务卡、缩略图和预览交互。
vi.mock('@/shared/composables/useToast', () => ({ useToast: () => ({ showToast: vi.fn() }) }))
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: { props: ['modelValue'], template: '<div v-if="modelValue"><slot /></div>' }
}))

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('任务卡附件', () => {
  it('默认展示图片和缺失提示，可预览，卸载时释放图片', async () => {
    const step: AgentStep = {
      nodeId: 'task',
      session: 'origin',
      actions: ['pause', 'stop'],
      controlRevision: 1,
      agent: 'agent',
      client: 'example',
      workspace: '/workspace',
      model: 'example/model',
      thinkingLevel: 'high',
      status: 'running',
      sent: true,
      missingImages: 1,
      retries: 0
    }
    const [group] = executionGroups(
      [step],
      [],
      [{ id: 'task', session: 'origin', input: '核对图片', images: ['shot.png'] }]
    )
    const fetch = vi.spyOn(agentFlowApi, 'image').mockResolvedValue(new Blob(['mock image']))
    const revoke = vi.fn()
    vi.stubGlobal('IntersectionObserver', undefined)
    vi.stubGlobal(
      'URL',
      class extends URL {
        static createObjectURL = () => 'blob:mock-image'
        static revokeObjectURL = revoke
      }
    )
    const root = document.createElement('div')
    const app = createApp({ render: () => h(ExecutionTask, { ...group.tasks[0], live: true }, () => []) })
    app.mount(root)
    try {
      await nextTick()
      await Promise.resolve()
      await nextTick()
      expect(fetch).toHaveBeenCalledWith('shot.png', expect.any(AbortSignal))
      expect(root.textContent).toContain('1 张图片未能保存')
      expect(root.querySelector('img')?.src).toBe('blob:mock-image')
      root.querySelector<HTMLButtonElement>('button[aria-label="预览图片 1"]')!.click()
      await nextTick()
      expect(root.querySelector<HTMLImageElement>('img[alt="参考图片预览"]')?.src).toBe('blob:mock-image')
    } finally {
      app.unmount()
    }
    expect(revoke).toHaveBeenCalledWith('blob:mock-image')
  })
})
