import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { promptChainsApi } from '@/api/prompts'
import { chainRecoveryKey as recoveryKey } from '@/features/extensions/prompts/stores/promptChains'
import { chainItemId } from '@/features/extensions/prompts/utils/promptChain'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import type { ChainDraft, ChainDraftRef, PromptChain, PromptChainInput } from '@/types/prompt-library'

type Recovery = { selection?: string; pending?: ChainDraft }

function restoreDrafts(
  list: ChainDraft[],
  drafts: Ref<ChainDraft[]>,
  storageError: Ref<string>,
  notice: Ref<string>
): Recovery {
  drafts.value = list
  let recovery: Recovery
  try {
    const raw = sessionStorage.getItem(recoveryKey)
    recovery = raw ? JSON.parse(raw) : {}
  } catch (cause) {
    storageError.value = `无法读取当前标签页的草稿。${apiErrorText(cause)}`
    return {}
  }
  const local = recovery.pending
  if (!local) return recovery
  const saved = list.find(item => item.id === local.id)
  if (saved && JSON.stringify(saved.graph) === JSON.stringify(local.graph)) return { selection: `draft:${saved.id}` }
  // 刷新时旧请求可能已经提交。修订不一致时不覆盖服务端版本。
  if ((saved?.updatedAt ?? 0) !== local.updatedAt) {
    local.id = chainItemId()
    local.updatedAt = 0
    notice.value = '原草稿已更改或删除，已将本页修改恢复为独立草稿。'
  }
  if (!local.updatedAt) drafts.value = [local, ...list]
  return { selection: `draft:${local.id}`, pending: local }
}

function bindLifecycle(
  graph: Ref<PromptChainInput>,
  isReady: () => boolean,
  generation: () => number,
  controller: AbortController,
  remember: () => void,
  autosave: () => void,
  reset: () => void
) {
  const checkpoint = () => {
    if (document.visibilityState !== 'hidden') return
    remember()
    autosave()
  }
  watch(graph, (_, __, onCleanup) => {
    if (!isReady() || controller.signal.aborted) return
    const task = window.setTimeout(remember, 250)
    onCleanup(() => window.clearTimeout(task))
  })
  const timer = window.setInterval(autosave, 3000)
  window.addEventListener('pagehide', remember)
  document.addEventListener('visibilitychange', checkpoint)
  onScopeDispose(() => {
    remember()
    window.clearInterval(timer)
    window.removeEventListener('pagehide', remember)
    document.removeEventListener('visibilitychange', checkpoint)
    controller.abort()
  })
  watch(generation, reset, { flush: 'sync' })
}

function buildDraftSnapshot(
  id: string,
  active: ChainDraft | undefined,
  current: PromptChain | undefined,
  graph: PromptChainInput
): ChainDraft {
  return {
    id,
    updatedAt: active?.updatedAt ?? 0,
    chainId: active?.chainId ?? current?.id ?? '',
    baseRevision: active?.baseRevision ?? current?.updatedAt ?? 0,
    graph
  }
}

function saveRecoverySnapshot(recovery: Recovery, storageError: Ref<string>) {
  try {
    sessionStorage.setItem(recoveryKey, JSON.stringify(recovery))
    storageError.value = ''
  } catch (cause) {
    storageError.value = `无法在当前标签页保留修改，请等草稿同步后再刷新。${apiErrorText(cause)}`
  }
}

function classifyDraftSyncFailure(cause: unknown, input: ChainDraft) {
  if (cause instanceof ApiError && cause.committed) {
    return { kind: 'committed' as const, error: apiErrorText(cause) }
  }
  if (cause instanceof ApiError && cause.status === 409) {
    return { kind: 'conflict' as const, id: chainItemId(), error: '' }
  }
  return {
    kind: 'retryable' as const,
    rejected: cause instanceof ApiError && cause.status < 500 ? input.graph : undefined,
    retryAfter: cause instanceof ApiError && cause.status < 500 ? 0 : Date.now() + 12_000,
    error: `草稿同步失败。${apiErrorText(cause)}`
  }
}

export function useChainDrafts(graph: Ref<PromptChainInput>, dirty: Ref<boolean>, busy: Ref<boolean>) {
  const auth = useAuthStore()
  const drafts = shallowRef<ChainDraft[]>([])
  const current = shallowRef<PromptChain>()
  const active = shallowRef<ChainDraft>()
  const syncing = ref(false),
    syncError = ref(''),
    storageError = ref(''),
    notice = ref('')
  const selection = computed(() => (active.value ? `draft:${active.value.id}` : current.value?.id))
  const hasDraft = computed(() => !!active.value || dirty.value)
  const savedGraph = computed(() => JSON.stringify(active.value?.graph))
  const pending = computed(() =>
    active.value ? !active.value.updatedAt || JSON.stringify(graph.value) !== savedGraph.value : dirty.value
  )
  let id = chainItemId()
  let ready = false
  const canRetry = ref(true)
  let retryAfter = 0
  let rejectedGraph: PromptChainInput | undefined
  let inFlight: Promise<void> | undefined
  const controller = new AbortController()

  const snapshot = () => buildDraftSnapshot(id, active.value, current.value, graph.value)

  function draftRef(): ChainDraftRef | undefined {
    const saved = active.value
    if (saved?.updatedAt) return { id: saved.id, updatedAt: saved.updatedAt }
  }

  function remember() {
    if (!ready || controller.signal.aborted) return
    saveRecoverySnapshot(
      { selection: selection.value, pending: pending.value || syncing.value ? snapshot() : undefined },
      storageError
    )
  }

  const restore = (list: ChainDraft[]) => restoreDrafts(list, drafts, storageError, notice)

  function select(entry?: PromptChain, draft?: ChainDraft) {
    ready = true
    current.value = entry
    active.value = draft
    id = draft?.id ?? chainItemId()
    canRetry.value = true
    retryAfter = 0
    rejectedGraph = undefined
    syncError.value = ''
  }

  function forget() {
    drafts.value = drafts.value.filter(item => item.id !== id)
    notice.value = ''
  }

  async function persist(input: ChainDraft, signal: AbortSignal) {
    syncing.value = true
    retryAfter = 0
    rejectedGraph = undefined
    syncError.value = ''
    try {
      const revision = await promptChainsApi.saveDraft(input, AbortSignal.any([signal, AbortSignal.timeout(30_000)]))
      if (signal.aborted) return
      const saved = { ...input, ...revision }
      active.value = saved
      drafts.value = [saved, ...drafts.value.filter(item => item.id !== saved.id)]
    } catch (cause) {
      if (signal.aborted) return
      const outcome = classifyDraftSyncFailure(cause, input)
      if (outcome.kind === 'committed') {
        canRetry.value = false
        syncError.value = outcome.error
      } else if (outcome.kind === 'conflict') {
        id = outcome.id
        active.value = { ...input, id, updatedAt: 0 }
        notice.value = '原草稿已更改或删除，本页修改将保存为独立草稿。'
        drafts.value = [active.value, ...drafts.value.filter(item => item.id !== input.id)]
      } else {
        rejectedGraph = outcome.rejected
        retryAfter = outcome.retryAfter
        syncError.value = outcome.error
      }
    } finally {
      if (!signal.aborted) {
        syncing.value = false
        inFlight = undefined
        remember()
      }
    }
  }

  function sync() {
    if (!canRetry.value) return
    if (!inFlight && pending.value && !controller.signal.aborted) inFlight = persist(snapshot(), controller.signal)
    return inFlight
  }

  // 切换前补写在请求期间发生的编辑。正式提交直接携带最新画布，只需等待旧请求结束。
  async function settle(flush: boolean) {
    const { signal } = controller
    await inFlight
    signal.throwIfAborted()
    if (flush && pending.value) {
      await sync()
      signal.throwIfAborted()
      if (pending.value) throw new Error(syncError.value || '草稿尚未同步，请稍后重试')
    }
  }

  function autosave() {
    if (!ready || busy.value || Date.now() < retryAfter) return
    if (rejectedGraph && JSON.stringify(rejectedGraph) === JSON.stringify(graph.value)) return
    void sync()
  }

  // 拖动时合并连续更新，刷新或切到后台时立即补记最后一帧。
  bindLifecycle(
    graph,
    () => ready,
    () => auth.generation,
    controller,
    remember,
    autosave,
    () => {
      controller.abort()
      drafts.value = []
      select()
      syncing.value = false
      notice.value = ''
      storageError.value = ''
    }
  )

  return {
    drafts,
    current,
    selection,
    hasDraft,
    pending,
    syncing,
    syncError,
    storageError,
    notice,
    canRetry,
    draftRef,
    restore,
    select,
    forget,
    remember,
    settle,
    sync
  }
}
