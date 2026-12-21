import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { agentFlowApi } from '@/api/agent-flow'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import { applyDelta, runSummary, validateSnapshot } from '@/features/agentflow/utils/runStream'
import type {
  AgentCatalogStreamMessage,
  AgentRunStreamMessage,
  AgentRun,
  AgentRunDetail,
  AgentRunSummary
} from '@/types/agent-flow'

function subscribe<T>(
  receive: (msg: T) => void,
  open: (onMessage: (msg: T) => void, signal: AbortSignal) => Promise<void>,
  streaming: Ref<boolean>,
  error: Ref<string>,
  onFinish?: () => void,
  onMissing?: () => void
) {
  let current: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let delay = 1500
  error.value = ''
  async function connect() {
    const controller = new AbortController()
    current = controller
    let retry = true
    try {
      await open(msg => {
        if (controller.signal.aborted) return
        receive(msg)
        if (controller.signal.aborted) return
        delay = 1500
        streaming.value = true
        error.value = ''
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
        controller.abort()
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
    current?.abort()
    clearTimeout(timer)
    streaming.value = false
  }
}

function mergeCatalog(
  current: AgentRunSummary[],
  items: AgentRunSummary[],
  selectedId: string,
  deleted: Set<string>,
  snapshot: boolean
) {
  const old = new Map(current.map(item => [item.id, item]))
  const selected = old.get(selectedId)
  const next = snapshot ? new Map<string, AgentRunSummary>() : old
  if (selected) next.set(selected.id, selected)
  for (const item of items) {
    if (deleted.has(item.id)) continue
    const known = old.get(item.id)
    next.set(item.id, known && known.revision > item.revision ? known : item)
  }
  const sorted = [...next.values()].sort((a, b) => b.updatedAt - a.updatedAt || (a.id < b.id ? -1 : 1))
  const recent = sorted.slice(0, 100)
  const pinned = next.get(selectedId)
  if (pinned && !recent.includes(pinned)) recent.push(pinned)
  return recent
}

export function useAgentRuns() {
  const auth = useAuthStore()
  const runs = shallowRef<AgentRunSummary[]>([])
  const selectedRunId = ref('')
  const detail = shallowRef<AgentRunDetail>()
  const activeRun = computed(() => detail.value?.run ?? null)
  const events = computed(() => detail.value?.events ?? [])
  const loadingRuns = ref(false)
  const runsError = ref('')
  const streamError = ref('')
  const catalogStreaming = ref(false)
  const runStreaming = ref(false)
  const deleted = new Set<string>()
  let stopCatalog: (() => void) | undefined
  let stopRun: (() => void) | undefined
  let selection: AbortController | undefined

  function updateCatalog(items: AgentRunSummary[], snapshot = false) {
    const recent = mergeCatalog(runs.value, items, selectedRunId.value, deleted, snapshot)
    runs.value = recent
    if (!selectedRunId.value) selectedRunId.value = recent[0]?.id ?? ''
  }

  function upsert(run: AgentRun) {
    if (deleted.has(run.id)) return false
    updateCatalog([runSummary(run)])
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
        if (msg.kind === 'catalog_snapshot') updateCatalog(msg.runs, true)
        else if (msg.kind === 'run_upsert') updateCatalog([msg.run])
        else if (msg.kind === 'run_deleted') forget(msg.runId)
        else throw new Error('运行目录消息无法识别，请核对网关版本。')
      },
      agentFlowApi.streamCatalog,
      catalogStreaming,
      runsError,
      () => {
        loadingRuns.value = false
      }
    )
  }

  function acceptSnapshot(id: string, value: AgentRunDetail) {
    if (selectedRunId.value !== id || deleted.has(id)) return
    validateSnapshot(id, value)
    if (detail.value && detail.value.run.revision > value.run.revision) return
    detail.value = { run: value.run, events: value.events }
    upsert(value.run)
  }

  function startRunStream(id: string) {
    stopRun?.()
    selection?.abort()
    detail.value = undefined
    streamError.value = ''
    if (!id) return
    selection = new AbortController()
    stopRun = subscribe<AgentRunStreamMessage>(
      msg => {
        if (selectedRunId.value !== id) return
        if (msg.kind === 'snapshot') return acceptSnapshot(id, msg)
        if (msg.runId !== id) throw new Error('运行编号不符，正在重新同步…')
        if (msg.kind === 'run_deleted') return forget(id)
        const next = applyDelta(detail.value, msg)
        if (next === detail.value) return
        detail.value = next
        upsert(next.run)
      },
      (receive, signal) => agentFlowApi.streamRun(id, receive, signal),
      runStreaming,
      streamError,
      undefined,
      () => forget(id)
    )
  }

  async function reloadRun(id: string) {
    const signal = selection?.signal
    if (!signal || id !== selectedRunId.value) throw new Error('所选运行已变化')
    try {
      const snapshot = await agentFlowApi.getRun(id, signal)
      signal.throwIfAborted()
      acceptSnapshot(id, snapshot)
    } catch (cause) {
      if (!signal.aborted && cause instanceof ApiError && cause.status === 404) forget(id)
      throw cause
    }
  }

  async function removeRun(runId: string, force = false) {
    const generation = auth.generation
    await agentFlowApi.deleteRun(runId, force)
    if (generation !== auth.generation) return false
    forget(runId)
    return true
  }

  watch(selectedRunId, startRunStream, { flush: 'sync' })
  watch(
    [() => auth.generation, () => auth.isAuthenticated],
    () => {
      stopCatalog?.()
      stopRun?.()
      selection?.abort()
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
    selection?.abort()
  })

  return {
    runs,
    selectedRunId,
    activeRun,
    events,
    loadingRuns,
    runsError,
    streamError,
    catalogStreaming,
    runStreaming,
    startCatalogStream,
    reloadRun,
    removeRun,
    upsert
  }
}
