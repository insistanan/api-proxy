import { ref, onUnmounted, watch, type Ref } from 'vue'
import type { PluginTask, PluginAgent } from '@/types/agent-plugins'
import { pluginsApi } from '@/features/extensions/plugins/services/plugins'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'

interface TaskOptions {
  agent: Ref<PluginAgent>
  onPoll: (finished: boolean) => Promise<void> | void
  report: (cause: unknown) => void
}
export function usePluginTasks({ agent, onPoll, report }: TaskOptions) {
  const auth = useAuthStore()
  const task = ref<PluginTask>()
  const starting = ref(false)
  const taskWrites = useLatestLoad(starting)
  const cancelWrites = useLatestLoad()
  let taskRequest: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined

  function schedulePoll(delay: number) {
    clearTimeout(timer)
    timer = setTimeout(poll, delay)
  }

  async function poll() {
    if (!auth.isAuthenticated) return
    clearTimeout(timer)
    taskRequest?.abort()
    const request = new AbortController()
    taskRequest = request
    try {
      const result = await pluginsApi.tasks(agent.value, request.signal)
      if (request.signal.aborted) return
      const latest = result.tasks.sort((a, b) => b.started - a.started)[0]
      const wasRunning = task.value?.state === 'running'
      task.value = latest
      await onPoll(wasRunning && latest?.state !== 'running')
    } catch (cause) {
      if (!request.signal.aborted)
        report(new Error(`查询插件任务失败：${apiErrorText(cause)}；将继续检查，也可手动刷新。`))
    } finally {
      if (!request.signal.aborted) schedulePoll(task.value?.state === 'running' ? 1000 : 5000)
    }
  }

  function startTask(write: (signal: AbortSignal) => Promise<PluginTask>, afterStart?: () => void, onError = report) {
    if (starting.value) return
    return taskWrites.run(
      write,
      result => {
        taskRequest?.abort()
        task.value = result
        schedulePoll(500)
        afterStart?.()
      },
      onError
    )
  }

  function cancelTask() {
    const id = task.value?.id
    if (!id || cancelWrites.inFlight()) return
    return cancelWrites.run(
      signal => pluginsApi.cancel(id, signal),
      () => {},
      report
    )
  }

  function reset() {
    taskWrites.invalidate()
    cancelWrites.invalidate()
    taskRequest?.abort()
    clearTimeout(timer)
    task.value = undefined
  }
  watch(agent, () => {
    reset()
    void poll()
  })
  watch(() => auth.requestSignal, reset)
  onUnmounted(reset)
  return { task, starting, poll, startTask, cancelTask }
}
