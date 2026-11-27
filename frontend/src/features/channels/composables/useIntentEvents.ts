// 最近路由记录：加载、满意度反馈与纠正样本；协议切换时重置列表与展开状态。
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { intentApi, type IntentConfig, type IntentEvent, type IntentOptions, type IntentProtocol } from '@/features/channels/services/intent'

export function useIntentEvents(
  protocol: () => IntentProtocol,
  deps: {
    options: Ref<IntentOptions>
    saved: ComputedRef<IntentConfig | undefined>
    report: (cause: unknown) => void
    datasetRefresh: Ref<number>
  }
) {
  const { options, saved, report, datasetRefresh } = deps
  const events = ref<IntentEvent[]>([])
  const expandedEvents = ref(new Set<string>())
  const eventsLoading = ref(false)
  const feedbackBusy = ref(false)
  const correctionTasks = ref<Record<string, string>>({})
  const correctionSaved = ref<Record<string, string>>({})
  const correctionOptions = computed(() => {
    const tasks = (options.value.tasks ?? []).map(task => ({ id: task.id, name: task.name }))
    for (const group of saved.value?.groups ?? []) {
      for (const id of group.tasks) if (!tasks.some(task => task.id === id)) tasks.push({ id, name: `自定义：${id}` })
    }
    return [...tasks, { id: 'unmatched', name: '无法确定或多个独立任务' }]
  })
  async function loadEvents() {
    const target = protocol()
    eventsLoading.value = true
    try {
      const result = await intentApi.events(target)
      if (target === protocol()) events.value = result
    } catch (cause) {
      if (target === protocol()) report(cause)
    } finally {
      eventsLoading.value = false
    }
  }
  async function feedback(event: IntentEvent, good: boolean) {
    if (feedbackBusy.value) return
    feedbackBusy.value = true
    try {
      await intentApi.feedback(event.protocol, event.requestId, good)
      await loadEvents()
    } catch (cause) {
      report(cause)
    } finally {
      feedbackBusy.value = false
    }
  }
  async function correctTask(event: IntentEvent) {
    const task = correctionTasks.value[event.requestId]
    if (!task || feedbackBusy.value) return
    feedbackBusy.value = true
    try {
      const result = await intentApi.correctTask(event.protocol, event.requestId, task)
      correctionSaved.value[event.requestId] = result.datasetId
      datasetRefresh.value++
    } catch (cause) {
      report(cause)
    } finally {
      feedbackBusy.value = false
    }
  }
  function resetEvents() {
    events.value = []
    expandedEvents.value.clear()
  }
  return {
    events,
    expandedEvents,
    eventsLoading,
    feedbackBusy,
    correctionTasks,
    correctionSaved,
    correctionOptions,
    loadEvents,
    feedback,
    correctTask,
    resetEvents
  }
}
