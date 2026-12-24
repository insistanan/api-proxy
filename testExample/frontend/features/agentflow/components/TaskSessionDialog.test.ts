// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, reactive, type App, type Slots } from 'vue'
import TaskSessionDialog from '@/features/agentflow/components/TaskSessionDialog.vue'
import { localHistory } from '@/api/local-sessions'
import type { AgentControl, AgentStep } from '@/types/agent-flow'

vi.mock('@/shared/stores/auth', () => ({
  useAuthStore: () => ({ isAuthenticated: true, requestSignal: new AbortController().signal })
}))
vi.mock('@/shared/components/overlay/AppDialog.vue', () => ({
  default: (_: unknown, { slots }: { slots: Slots }) => h('section', [slots.default?.(), slots.actions?.()])
}))

let app: App
const root = document.createElement('div')
afterEach(() => {
  app.unmount()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('按会话身份重查，刷新保留草稿，换轮前必须重新绑定，终态只读', async () => {
  vi.useFakeTimers()
  const step = reactive<AgentStep>({
    nodeId: 'task',
    client: 'codex',
    session: 'worker',
    sessionId: 'session',
    workspace: 'D:/example',
    turn: 'turn-1',
    model: 'sample/model',
    thinkingLevel: 'high',
    agent: 'worker',
    status: 'running',
    sent: true,
    retries: 0,
    actions: ['message'],
    controlRevision: 1
  })
  const lookup = vi.spyOn(localHistory, 'resolve').mockRejectedValueOnce(new Error('尚未落盘')).mockResolvedValue({
    agent: 'codex',
    id: 'session',
    key: 'key',
    project: step.workspace,
    source: 'session.jsonl',
    summary: '',
    updated: 1,
    title: '原生对话'
  })
  const messages = vi.spyOn(localHistory, 'messages').mockRejectedValue(new Error('读取中'))
  const submit = vi.fn(async () => true)
  const command = (action: 'message' | 'resume'): AgentControl => ({
    action,
    controlRevision: 1,
    commandId: 'example-id',
    taskRevision: step.controlRevision,
    turn: step.turn
  })
  app = createApp(TaskSessionDialog, {
    step,
    title: '分析',
    busy: false,
    locked: false,
    notice: '',
    error: '',
    reloadRequired: false,
    command,
    submit,
    eligible: (cmd: AgentControl) => cmd.taskRevision === step.controlRevision && step.actions.includes(cmd.action)
  })
  app.mount(root)
  await vi.advanceTimersByTimeAsync(0)
  expect(lookup).toHaveBeenCalledWith('codex', 'session', 'D:/example', expect.any(AbortSignal))
  const field = root.querySelector('textarea')!
  field.value = '补充资料'
  field.dispatchEvent(new Event('input'))
  await vi.advanceTimersByTimeAsync(20000)
  expect(lookup).toHaveBeenCalledTimes(2)
  expect(messages).toHaveBeenCalledTimes(2)
  expect(root.querySelector('[aria-label="删除"]')).toBeNull()
  expect(field.value).toBe('补充资料')
  step.turn = 'turn-2'
  step.controlRevision++
  await nextTick()
  const send = () => field.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true }))
  send()
  expect(submit).not.toHaveBeenCalled()
  const bind = [...root.querySelectorAll('button')].find(item => item.textContent?.includes('使用当前轮次'))
  bind!.click()
  send()
  await vi.advanceTimersByTimeAsync(0)
  expect(submit).toHaveBeenCalledWith(expect.objectContaining({ action: 'message', turn: 'turn-2', input: '补充资料' }))
  step.status = 'completed'
  step.actions = []
  await nextTick()
  expect(root.querySelector('textarea')).toBeNull()
})
