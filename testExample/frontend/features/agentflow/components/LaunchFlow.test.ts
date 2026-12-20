// @vitest-environment jsdom
import { createApp, h, nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { agentFlowApi } from '@/api/agent-flow'
import LaunchFlow from '@/features/agentflow/components/LaunchFlow.vue'
import { ApiError } from '@/shared/services/http'
import type { AgentFlowInput, AgentRunDetail } from '@/types/agent-flow'

// 只替换通用控件与网络调用，保留启动、结果核对和重发逻辑。
vi.mock('@/shared/composables/useToast', () => ({ useToast: () => ({ showToast: vi.fn() }) }))
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/shared/ui/button/Button.vue', () => ({ default: { template: '<button><slot /></button>' } }))

function result(id: string, graph: AgentFlowInput): AgentRunDetail {
  return {
    run: {
      id: `web-${id}`,
      flowId: 'flow-a',
      source: 'web',
      status: 'running',
      title: graph.name,
      client: 'example',
      thinkingLevel: 'high',
      createdAt: 1,
      updatedAt: 1,
      revision: 1,
      taskCount: 1,
      eventCount: 0,
      graph,
      execution: {
        controlRevision: 1,
        actions: ['pause', 'stop'],
        confirmedDigest: 'mock-digest',
        plan: {
          title: graph.name,
          version: 1,
          sessions: [
            {
              id: 's1',
              kind: 'new',
              client: 'example',
              workspace: '/project',
              model: 'example/chat',
              thinkingLevel: 'high'
            }
          ],
          tasks: [{ id: 'task', session: 's1', input: graph.nodes[1].content!, images: graph.nodes[1].images }]
        },
        sessions: [{ id: 's1', kind: 'new', client: 'example', workspace: '/project', scope: 'test' }],
        steps: [
          {
            nodeId: 'task',
            session: 's1',
            actions: ['pause', 'stop'],
            controlRevision: 1,
            agent: 'agent',
            client: 'example',
            model: 'example/chat',
            thinkingLevel: 'high',
            workspace: '/workspace',
            status: 'pending',
            sent: false,
            retries: 0
          }
        ]
      }
    },
    events: []
  }
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('编排启动确认', () => {
  it('不完整的启动响应不能解锁新启动，核对未找到后只重发原编号和原快照', async () => {
    const graph: AgentFlowInput = {
      name: '原编排',
      nodes: [
        { id: 'agent', kind: 'agent', agentId: 'example', x: 0, y: 0 },
        { id: 'task', kind: 'task', content: '原任务', images: ['original.png'], x: 300, y: 0 }
      ],
      edges: [{ source: 'agent', target: 'task', kind: 'bind' }]
    }
    const launch = vi
      .spyOn(agentFlowApi, 'launch')
      .mockImplementation(async (id, _flow, snapshot) => result(id, snapshot))
    launch.mockImplementationOnce(async (id, _flow, snapshot) => {
      const detail = result(id, snapshot)
      delete detail.run.execution
      return detail
    })
    const getRun = vi
      .spyOn(agentFlowApi, 'getRun')
      .mockResolvedValueOnce(result('other', graph))
      .mockRejectedValueOnce(new ApiError('尚未找到', 404))
    const onLaunched = vi.fn()
    const root = document.createElement('div')
    const app = createApp({
      render: () => h(LaunchFlow, { draft: () => graph, flowId: 'flow-a', disabled: false, onLaunched })
    })
    const click = async (text: string) => {
      const button = Array.from(root.querySelectorAll('button')).find(item => item.textContent?.trim() === text)
      expect(button).toBeDefined()
      button!.click()
      await Promise.resolve()
      await nextTick()
    }
    app.mount(root)
    try {
      await click('启动编排')
      const id = launch.mock.calls[0][0]
      graph.name = '后续编辑'
      graph.nodes[1].content = '新任务'
      graph.nodes[1].images?.splice(0, 1)
      graph.edges[0].target = 'other'
      expect(root.textContent).not.toContain('重发原启动请求')
      await click('核对启动结果')
      expect(getRun).toHaveBeenCalledWith(`web-${id}`)
      expect(onLaunched).not.toHaveBeenCalled()
      expect(root.textContent).not.toContain('重发原启动请求')
      await click('核对启动结果')
      expect(launch).toHaveBeenCalledTimes(1)
      await click('重发原启动请求')
      expect(launch).toHaveBeenCalledTimes(2)
      expect(launch.mock.calls[1]).toEqual(launch.mock.calls[0])
      expect(launch.mock.calls[1][2].nodes[1]).toMatchObject({ content: '原任务', images: ['original.png'] })
      expect(launch.mock.calls[1][2].edges[0].target).toBe('task')
      expect(onLaunched).toHaveBeenCalledTimes(1)
      expect(onLaunched.mock.calls[0][0]).toMatchObject({ id: `web-${id}`, title: '原编排' })
    } finally {
      app.unmount()
    }
  })
})
