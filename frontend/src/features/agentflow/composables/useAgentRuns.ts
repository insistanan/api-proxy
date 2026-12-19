import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { toCanvasEdge, toCanvasNode } from '@/features/agentflow/utils/graph'
import type { AgentCatalogStreamMessage, AgentRunStreamMessage, AgentRun, AgentRunEvent } from '@/types/agent-flow'

function subscribe<T>(
  receive: (msg: T) => void,
  open: (onMessage: (msg: T) => void, signal: AbortSignal) => Promise<void>,
  streaming: Ref<boolean>,
  error: Ref<string>,
  onFinish?: () => void,
  onMissing?: () => void
) {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  let delay = 1500
  error.value = ''
  async function connect() {
    let retry = true
    try {
      await open(msg => {
        if (controller.signal.aborted) return
        delay = 1500
        streaming.value = true
        error.value = ''
        receive(msg)
      }, controller.signal)
      if (!controller.signal.aborted) error.value = '实时连接中断，正在重新同步…'
    } catch (cause) {
      if (controller.signal.aborted) return
      if (cause instanceof ApiError && cause.status === 404 && onMissing) {
        retry = false
        onMissing()
        return
      }
      retry = !(cause instanceof ApiError && [401, 403, 404].includes(cause.status))
      error.value = apiErrorText(cause)
    } finally {
      if (!controller.signal.aborted) {
        streaming.value = false
        onFinish?.()
        if (retry) {
          timer = setTimeout(connect, delay)
          delay = Math.min(delay * 2, 30000)
        }
      }
    }
  }
  void connect()
  return () => {
    controller.abort()
    clearTimeout(timer)
    streaming.value = false
  }
}

export function useAgentRuns() {
  const auth = useAuthStore()
  const runs = ref<AgentRun[]>([])
  const selectedRunId = ref('')
  const events = ref<AgentRunEvent[]>([])
  const loadingRuns = ref(false)
  const runsError = ref('')
  const streamError = ref('')
  const catalogStreaming = ref(false)
  const runStreaming = ref(false)
  const activeRun = computed(() => runs.value.find(item => item.id === selectedRunId.value) ?? null)
  const activeCanvasNodes = computed(() => activeRun.value?.graph.nodes.map(toCanvasNode) ?? [])
  const activeCanvasEdges = computed(() => activeRun.value?.graph.edges.map(toCanvasEdge) ?? [])
  const deleted = new Set<string>()
  let stopCatalog: (() => void) | undefined
  let stopRun: (() => void) | undefined

  function upsert(run: AgentRun) {
    if (deleted.has(run.id)) return false
    const current = runs.value.find(item => item.id === run.id)
    if (current && current.updatedAt >= run.updatedAt) return true
    runs.value = [run, ...runs.value.filter(item => item.id !== run.id)].sort((a, b) => b.updatedAt - a.updatedAt)
    if (!selectedRunId.value) selectedRunId.value = run.id
    return true
  }

  function forget(id: string) {
    deleted.add(id)
    runs.value = runs.value.filter(item => item.id !== id)
    if (selectedRunId.value === id) selectedRunId.value = runs.value[0]?.id ?? ''
  }

  function startCatalogStream() {
    stopCatalog?.()
    loadingRuns.value = true
    stopCatalog = subscribe<AgentCatalogStreamMessage>(
      msg => {
        loadingRuns.value = false
        if (msg.kind === 'catalog_snapshot') {
          const selected = activeRun.value
          // 目录只包含最近 100 条，也可能早于刚收到的详情或启动响应。删除以通知或详情 404 为准。
          const current = new Map(runs.value.map(run => [run.id, run]))
          runs.value = msg.runs
            .filter(item => !deleted.has(item.id))
            .map(item => {
              const known = current.get(item.id)
              return known && known.updatedAt > item.updatedAt ? known : item
            })
            .sort((a, b) => b.updatedAt - a.updatedAt)
          if (selected && !activeRun.value) upsert(selected)
          if (!activeRun.value) selectedRunId.value = runs.value[0]?.id ?? ''
        } else if (msg.kind === 'run_upsert') upsert(msg.run)
        else forget(msg.runId)
      },
      agentFlowApi.streamCatalog,
      catalogStreaming,
      runsError,
      () => {
        loadingRuns.value = false
      }
    )
  }

  function startRunStream(id: string) {
    stopRun?.()
    events.value = []
    streamError.value = ''
    if (!id) return
    stopRun = subscribe<AgentRunStreamMessage>(
      msg => {
        if (selectedRunId.value !== id) return
        if (msg.kind === 'run_deleted') return forget(msg.runId)
        upsert(msg.run)
        if (msg.kind === 'snapshot') events.value = msg.events ?? []
        if (msg.kind === 'event' && !events.value.some(item => item.id === msg.event.id)) {
          events.value = [...events.value, msg.event].sort((a, b) => a.id - b.id)
        }
      },
      (receive, signal) => agentFlowApi.streamRun(id, receive, signal),
      runStreaming,
      streamError,
      undefined,
      () => forget(id)
    )
  }

  async function removeRun(runId: string) {
    const generation = auth.generation
    await agentFlowApi.deleteRun(runId)
    if (generation !== auth.generation) return false
    forget(runId)
    return true
  }

  watch(selectedRunId, startRunStream, { flush: 'sync' })
  watch(
    () => auth.generation,
    () => {
      stopCatalog?.()
      stopRun?.()
      deleted.clear()
      loadingRuns.value = false
      runs.value = []
      selectedRunId.value = ''
      runsError.value = ''
      streamError.value = ''
    },
    { flush: 'sync' }
  )
  watch([() => auth.generation, () => auth.isAuthenticated], ([, active]) => {
    if (active) startCatalogStream()
  })
  onScopeDispose(() => {
    stopCatalog?.()
    stopRun?.()
  })

  return {
    runs,
    selectedRunId,
    activeRun,
    activeCanvasNodes,
    activeCanvasEdges,
    events,
    loadingRuns,
    runsError,
    streamError,
    catalogStreaming,
    runStreaming,
    startCatalogStream,
    removeRun,
    upsert
  }
}
