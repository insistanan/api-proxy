import { computed, onMounted, ref, watch, type Ref } from 'vue'
import type { Edge } from '@xyflow/vue'
import { promptChainsApi } from '@/api/prompts'
import { useChainDrafts } from '@/features/extensions/prompts/composables/useChainDrafts'
import { useChainMutations } from '@/features/extensions/prompts/composables/useChainMutations'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import { card, emptyCard, link, toChain, type CardNode } from '@/features/extensions/prompts/utils/promptChain'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptChainInput } from '@/types/prompt-library'

function createTemplateSwitchers(
  store: ReturnType<typeof usePromptChainsStore>,
  editor: ReturnType<typeof useChainDrafts>,
  pickingTemplate: Ref<boolean>,
  switchTo: (key?: string, initial?: PromptChainInput) => Promise<void> | undefined
) {
  function applyTemplate(id: string) {
    const template = store.templates.find(item => item.id === id)
    if (!template) return
    return switchTo(undefined, {
      name: `${template.name.slice(0, 195)} 副本`,
      nodes: template.nodes,
      edges: template.edges
    })
  }

  function editTemplate(id: string) {
    const entry = store.templates.find(item => item.id === id)
    if (!entry) return
    if (editor.current.value?.id === id) {
      pickingTemplate.value = false
      return
    }
    const draft = editor.drafts.value.find(item => item.chainId === id && item.baseRevision === entry.updatedAt)
    return switchTo(draft ? `draft:${draft.id}` : id)
  }

  return { applyTemplate, editTemplate }
}

export function usePromptChains() {
  const store = usePromptChainsStore()
  const auth = useAuthStore()
  const { askConfirm, cancelConfirm, dialog } = useConfirm()
  const { showToast } = useToast()
  const loading = ref(true),
    busy = ref(false),
    error = ref(''),
    loadError = ref('')
  const reads = useLatestLoad(loading),
    writes = useLatestLoad(busy)
  const name = ref(''),
    nodes = ref<CardNode[]>([]),
    edges = ref<Edge[]>([])
  const graph = computed(() => toChain(name.value, nodes.value, edges.value))
  const { dirty, markSaved } = useDraftSnapshot(() => graph.value)
  const editor = useChainDrafts(graph, dirty, busy)
  const { drafts, current, selection, hasDraft, pending, syncing, syncError, storageError, notice, canRetry, sync } =
    editor
  const canvasKey = ref(0)
  const saveAs = ref<{ kind: 'record' | 'template'; name: string } | null>(null)
  const pickingTemplate = ref(false)

  function display(input?: PromptChainInput) {
    name.value = input?.name ?? ''
    nodes.value = input ? input.nodes.map(card) : [emptyCard()]
    edges.value = input ? input.edges.map(link) : []
  }

  function open(key?: string, initial?: PromptChainInput) {
    const draft = drafts.value.find(item => `draft:${item.id}` === key)
    const entry = store.entries.find(item => item.id === (draft?.chainId ?? key))
    const stale = draft?.chainId && draft.baseRevision !== entry?.updatedAt
    if (stale) notice.value = '原提示词链已更改或删除，草稿将另存为新记录。'
    editor.select(stale ? undefined : entry, draft)
    display(current.value)
    markSaved()
    if (initial || draft) display(initial ?? draft?.graph)
    error.value = ''
    saveAs.value = null
    pickingTemplate.value = false
    canvasKey.value++
    editor.remember()
  }

  function switchTo(key?: string, initial?: PromptChainInput) {
    if (busy.value || (key && key === selection.value)) return
    return write(
      () => editor.settle(true),
      () => {
        notice.value = ''
        open(key, initial)
      }
    )
  }

  const { applyTemplate, editTemplate } = createTemplateSwitchers(store, editor, pickingTemplate, switchTo)

  function load() {
    loadError.value = ''
    return reads.run(
      signal => Promise.all([promptChainsApi.list(signal), promptChainsApi.listDrafts(signal)]),
      ([entries, list]) => {
        store.entries = entries
        const recovery = editor.restore(list)
        const key = recovery.selection
        const exists = entries.some(entry => entry.id === key) || drafts.value.some(item => `draft:${item.id}` === key)
        const latest = list.length ? `draft:${list[0].id}` : store.records[0]?.id
        open(exists ? key : latest, recovery.pending?.graph)
      },
      cause => {
        loadError.value = apiErrorText(cause)
      }
    )
  }

  function write<T>(action: () => Promise<T>, apply: (result: T) => void) {
    if (busy.value) return
    error.value = ''
    return writes.run(action, apply, cause => {
      const message = apiErrorText(cause)
      if (message !== syncError.value) error.value = message
    })
  }

  function removeNode(id: string) {
    askConfirm({
      message: '删除此节点及其关联的连线？',
      confirmText: '删除节点',
      action: () => {
        nodes.value = nodes.value.filter(n => n.id !== id)
        edges.value = edges.value.filter(e => e.source !== id && e.target !== id)
      }
    })
  }

  const { save, discard, remove, removeTemplate } = useChainMutations({
    graph,
    name,
    error,
    saveAs,
    store,
    editor,
    write,
    markSaved,
    open,
    showToast,
    askConfirm
  })

  watch(
    () => auth.generation,
    () => {
      reads.invalidate()
      writes.invalidate()
      cancelConfirm()
      open()
    },
    { flush: 'sync' }
  )
  onMounted(load)

  return {
    store,
    loading,
    busy,
    error,
    loadError,
    current,
    name,
    nodes,
    edges,
    dirty,
    dialog,
    canvasKey,
    drafts,
    selection,
    hasDraft,
    pending,
    syncing,
    syncError,
    storageError,
    notice,
    canRetry,
    sync,
    saveAs,
    pickingTemplate,
    applyTemplate,
    editTemplate,
    removeTemplate,
    load,
    switchTo,
    save,
    remove,
    removeNode,
    discard
  }
}
