import { computed, onMounted, ref, watch } from 'vue'
import type { Edge } from '@xyflow/vue'
import { promptChainsApi } from '@/api/prompts'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import { card, emptyCard, link, toChain, type CardNode } from '@/features/extensions/prompts/utils/promptChain'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptChain } from '@/types/prompt-library'

export function usePromptChains() {
  const store = usePromptChainsStore()
  const auth = useAuthStore()
  const { askConfirm, cancelConfirm, dialog } = useConfirm()
  const { showToast } = useToast()
  const loading = ref(true), busy = ref(false), error = ref(''), loadError = ref('')
  const reads = useLatestLoad(loading), writes = useLatestLoad(busy)
  const current = ref<PromptChain>()
  const name = ref(''), nodes = ref<CardNode[]>([]), edges = ref<Edge[]>([])
  const draft = computed(() => toChain(name.value, nodes.value, edges.value))
  const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
  const canvasKey = ref(0)
  const copyName = ref<string | null>(null)

  function open(entry?: PromptChain) {
    current.value = entry
    name.value = entry?.name ?? ''
    nodes.value = entry ? entry.nodes.map(card) : [emptyCard()]
    edges.value = entry ? entry.edges.map(link) : []
    error.value = ''
    copyName.value = null
    canvasKey.value++
    markSaved()
  }

  function switchTo(entry?: PromptChain) {
    if (busy.value || (entry && entry.id === current.value?.id)) return
    if (!dirty.value) return open(entry)
    askConfirm({ message: '放弃当前模板未保存的修改？', confirmText: '放弃修改', action: () => open(entry) })
  }

  async function load() {
    loadError.value = ''
    return reads.run(promptChainsApi.list, entries => {
      store.entries = entries
      open(entries[0])
    }, cause => { loadError.value = apiErrorText(cause) })
  }

  function write<T>(action: () => Promise<T>, apply: (result: T) => void) {
    if (busy.value) return
    error.value = ''
    return writes.run(action, apply, cause => { error.value = apiErrorText(cause) })
  }

  function save() {
    const input = { ...draft.value, name: (copyName.value ?? name.value).trim() }
    const blank = input.nodes.findIndex(n => !n.content.trim())
    if (!input.name || !input.nodes.length || blank >= 0) {
      error.value = !input.name ? '请填写模板名称' : !input.nodes.length ? '请添加节点' : `请填写节点 ${blank + 1} 的内容`
      return
    }
    const original = copyName.value === null ? current.value : undefined
    return write(() => original
      ? promptChainsApi.update({ ...original, ...input })
      : promptChainsApi.create(input), saved => {
      store.upsert(saved)
      current.value = saved
      name.value = saved.name
      copyName.value = null
      markSaved()
      showToast('提示词链已保存', 'success')
    })
  }

  function remove() {
    const entry = current.value
    if (!entry) return
    askConfirm({
      message: `删除模板「${entry.name}」及其全部节点和连线？${dirty.value ? '未保存的修改也会丢失。' : ''}此操作不可恢复。`,
      confirmText: '删除模板',
      action: () => write(() => promptChainsApi.remove(entry), () => {
        store.remove(entry.id)
        open(store.entries[0])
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
    copyName, load, switchTo, save, remove, removeNode
  }
}
