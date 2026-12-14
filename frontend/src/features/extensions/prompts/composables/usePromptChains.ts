import { computed, onMounted, ref, watch } from 'vue'
import type { Edge } from '@xyflow/vue'
import { promptChainsApi } from '@/api/prompts'
import { useChainDrafts } from '@/features/extensions/prompts/composables/useChainDrafts'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import { card, emptyCard, link, toChain, type CardNode } from '@/features/extensions/prompts/utils/promptChain'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptChainInput } from '@/types/prompt-library'

export function usePromptChains() {
  const store = usePromptChainsStore()
  const auth = useAuthStore()
  const { askConfirm, cancelConfirm, dialog } = useConfirm()
  const { showToast } = useToast()
  const loading = ref(true), busy = ref(false), error = ref(''), loadError = ref('')
  const reads = useLatestLoad(loading), writes = useLatestLoad(busy)
  const name = ref(''), nodes = ref<CardNode[]>([]), edges = ref<Edge[]>([])
  const graph = computed(() => toChain(name.value, nodes.value, edges.value))
  const { dirty, markSaved } = useDraftSnapshot(() => graph.value)
  const editor = useChainDrafts(graph, dirty, busy)
  const { drafts, current, selection, hasDraft, pending, syncing, syncError, storageError, notice, canRetry, sync } = editor
  const canvasKey = ref(0)
  const copyName = ref<string | null>(null)

  function display(input?: PromptChainInput) {
    name.value = input?.name ?? ''
    nodes.value = input ? input.nodes.map(card) : [emptyCard()]
    edges.value = input ? input.edges.map(link) : []
  }

  function open(key?: string, recovered?: PromptChainInput) {
    const draft = drafts.value.find(item => `draft:${item.id}` === key)
    const entry = store.entries.find(item => item.id === (draft?.chainId ?? key))
    const stale = draft?.chainId && draft.baseRevision !== entry?.updatedAt
    if (stale) notice.value = '原模板已更改或删除。保存将创建新模板，保留原有版本。'
    editor.select(stale ? undefined : entry, draft)
    display(current.value)
    markSaved()
    if (draft) display(recovered ?? draft.graph)
    error.value = ''
    copyName.value = null
    canvasKey.value++
    editor.remember()
  }

  function switchTo(key?: string) {
    if (busy.value || (key && key === selection.value)) return
    return write(() => editor.settle(true), () => {
      notice.value = ''
      open(key)
    })
  }

  function load() {
    loadError.value = ''
    return reads.run(signal => Promise.all([promptChainsApi.list(signal), promptChainsApi.listDrafts(signal)]), ([entries, list]) => {
      store.entries = entries
      const recovery = editor.restore(list)
      const key = recovery.selection
      const exists = entries.some(entry => entry.id === key) || drafts.value.some(item => `draft:${item.id}` === key)
      const latest = list.length ? `draft:${list[0].id}` : entries[0]?.id
      open(exists ? key : latest, recovery.pending?.graph)
    }, cause => { loadError.value = apiErrorText(cause) })
  }

  function write<T>(action: () => Promise<T>, apply: (result: T) => void) {
    if (busy.value) return
    error.value = ''
    return writes.run(action, apply, cause => {
      const message = apiErrorText(cause)
      if (message !== syncError.value) error.value = message
    })
  }

  function save() {
    const input = { ...graph.value, name: (copyName.value ?? name.value).trim() }
    const blank = input.nodes.findIndex(n => !n.content.trim())
    if (!input.name || !input.nodes.length || blank >= 0) {
      error.value = !input.name ? '请填写模板名称' : !input.nodes.length ? '请添加节点' : `请填写节点 ${blank + 1} 的内容`
      return
    }
    const original = copyName.value === null ? current.value : undefined
    return write(async () => {
      await editor.settle(false)
      const draft = editor.draftRef()
      return original ? promptChainsApi.update({ ...original, ...input }, draft) : promptChainsApi.create(input, draft)
    }, saved => {
      store.upsert(saved)
      editor.forget()
      editor.select(saved)
      name.value = saved.name
      copyName.value = null
      markSaved()
      editor.remember()
      showToast('提示词链已保存', 'success')
    })
  }

  function discard() {
    askConfirm({
      message: '放弃当前草稿及其未同步的修改？已保存的模板会保留。', confirmText: '放弃草稿',
      action: () => write(async () => {
        await editor.settle(false)
        const draft = editor.draftRef()
        if (draft) await promptChainsApi.discardDraft(draft)
      }, () => {
        editor.forget()
        open(current.value?.id)
      })
    })
  }

  function remove() {
    const entry = current.value
    if (!entry) return
    askConfirm({
      message: `删除模板「${entry.name}」及其全部节点和连线？${hasDraft.value ? '当前草稿也将删除。' : ''}此操作不可恢复。`,
      confirmText: '删除模板',
      action: () => write(async () => {
        await editor.settle(false)
        return promptChainsApi.remove(entry, editor.draftRef())
      }, () => {
        editor.forget()
        store.remove(entry.id)
        open(store.entries[0]?.id)
        showToast('模板已删除', 'success')
      })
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

  watch(() => auth.generation, () => {
    reads.invalidate(); writes.invalidate()
    cancelConfirm()
    open()
  }, { flush: 'sync' })
  onMounted(load)

  return {
    store, loading, busy, error, loadError, current, name, nodes, edges, dirty, dialog, canvasKey,
    drafts, selection, hasDraft, pending, syncing, syncError, storageError, notice, canRetry, sync,
    copyName, load, switchTo, save, remove, removeNode, discard
  }
}
