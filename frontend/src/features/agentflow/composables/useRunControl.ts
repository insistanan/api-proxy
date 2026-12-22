import { computed, onScopeDispose, ref, watch } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { createRequestId } from '@/features/agentflow/utils/graph'
import type {
  AgentAction,
  AgentAppendInput,
  AgentControl,
  AgentExecution,
  AgentRun,
  AgentStep
} from '@/types/agent-flow'

interface ControlTarget {
  run: AgentRun
  plan: AgentExecution
  reload: (id: string) => Promise<void>
}

// 面板按运行挂载。编辑、停止确认和提交使用同一份目标身份。
export function useRunControl(target: ControlTarget) {
  const auth = useAuthStore()
  const id = target.run.id
  const controller = new AbortController()
  const busy = ref(false)
  const error = ref('')
  const notice = ref('')
  const reloadRequired = ref(false)
  const unconfirmed = ref(false)
  const pendingAppend = ref<AgentAppendInput>()
  const locked = computed(() => busy.value || reloadRequired.value)
  const cancel = () => controller.abort()
  watch([() => auth.generation, () => auth.isAuthenticated, () => target.run.id], cancel, { flush: 'sync' })
  onScopeDispose(cancel)

  function command(action: AgentAction, step?: AgentStep): AgentControl {
    const cmd: AgentControl = { action, commandId: createRequestId(), controlRevision: target.plan.controlRevision }
    if (step) {
      cmd.nodeId = step.nodeId
      cmd.taskRevision = step.controlRevision
      cmd.turn = step.turn
      if (action === 'resume') cmd.decisionId = step.decisionId
    }
    return cmd
  }

  function eligible(cmd: AgentControl) {
    if (controller.signal.aborted || cmd.controlRevision !== target.plan.controlRevision) return false
    if (!cmd.nodeId) return target.plan.actions.includes(cmd.action)
    const step = target.plan.steps.find(s => s.nodeId === cmd.nodeId)
    return (
      !!step &&
      step.controlRevision === cmd.taskRevision &&
      step.turn === cmd.turn &&
      (cmd.action !== 'resume' || step.decisionId === cmd.decisionId) &&
      step.actions.includes(cmd.action)
    )
  }

  async function readBack() {
    reloadRequired.value = true
    try {
      await target.reload(id)
      if (controller.signal.aborted) return
      reloadRequired.value = false
      error.value = ''
    } catch (cause) {
      if (!controller.signal.aborted) error.value = `读取运行失败，请重新读取。${apiErrorText(cause)}`
    }
  }

  async function refresh() {
    if (busy.value || controller.signal.aborted) return
    busy.value = true
    try {
      await readBack()
    } finally {
      busy.value = false
    }
  }

  async function send(
    commandId: string,
    request: () => ReturnType<typeof agentFlowApi.control>,
    acceptedNotice: string
  ): Promise<boolean> {
    if (locked.value || controller.signal.aborted) return false
    notice.value = ''
    unconfirmed.value = false
    busy.value = true
    error.value = ''
    let accepted = false
    try {
      const receipt = await request()
      if (controller.signal.aborted) return false
      if (
        receipt?.runId !== id ||
        receipt.commandId !== commandId ||
        !Number.isSafeInteger(receipt.acceptedAt) ||
        receipt.acceptedAt <= 0
      ) {
        throw new Error('未收到对应的命令回执')
      }
      accepted = true
      notice.value = acceptedNotice
    } catch (cause) {
      if (controller.signal.aborted) return false
      if (cause instanceof ApiError && cause.committed) {
        accepted = true
        notice.value = `操作已受理。${apiErrorText(cause)}`
      } else if (cause instanceof ApiError && cause.status >= 400 && cause.status < 500 && cause.status !== 408) {
        error.value = apiErrorText(cause)
        if (cause.status !== 409 && cause.status !== 404) return false
        notice.value = '操作未提交，请核对最新状态后重新选择。'
      } else {
        unconfirmed.value = true
        notice.value = `操作结果未确认，请先核对任务状态。${apiErrorText(cause)}`
      }
    } finally {
      if (notice.value && !controller.signal.aborted) {
        const requestError = error.value
        await readBack()
        if (!reloadRequired.value && requestError) error.value = requestError
      }
      busy.value = false
    }
    return accepted
  }

  function submit(cmd: AgentControl): Promise<boolean> {
    if (!eligible(cmd)) {
      error.value = '目标已变化，请核对最新状态后重新选择。'
      return Promise.resolve(false)
    }
    return send(
      cmd.commandId,
      () => agentFlowApi.control(id, cmd, controller.signal),
      cmd.action === 'check' ? '已请求核对轮次。' : '操作已受理，请以任务状态为准。'
    )
  }

  async function append(input: AgentAppendInput): Promise<boolean> {
    if (locked.value || controller.signal.aborted) return false
    if (
      pendingAppend.value &&
      pendingAppend.value !== input &&
      JSON.stringify(pendingAppend.value) !== JSON.stringify(input)
    ) {
      error.value = '上一次追加结果尚未确认，请先核对原请求。'
      return false
    }
    pendingAppend.value = input
    const accepted = await send(
      input.id,
      () => agentFlowApi.appendTasks(id, input, controller.signal),
      '任务已追加，按前置依赖和会话顺序执行。'
    )
    if (accepted || !unconfirmed.value) pendingAppend.value = undefined
    return accepted
  }

  return {
    busy,
    locked,
    notice,
    error,
    reloadRequired,
    unconfirmed,
    pendingAppend,
    command,
    eligible,
    submit,
    append,
    refresh
  }
}
