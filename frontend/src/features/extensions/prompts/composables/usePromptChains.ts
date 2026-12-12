import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import type { Edge } from '@xyflow/vue'
import { promptChainsApi } from '@/api/prompts'
import { usePromptChainsStore } from '@/features/extensions/prompts/stores/promptChains'
import { card, emptyCard, link, toChain, type CardNode } from '@/features/extensions/prompts/utils/promptChain'
import { useConfirm } from '@/shared/composables/useConfirm'
import { useDraftSnapshot } from '@/shared/composables/useDraftSnapshot'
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
  const current = ref<PromptChain>()
  const name = ref(''), nodes = ref<CardNode[]>([]), edges = ref<Edge[]>([])
  const draft = computed(() => toChain(name.value, nodes.value, edges.value))
  const { dirty, markSaved } = useDraftSnapshot(() => draft.value)
  const controller = new AbortController()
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
    loading.value = true
    loadError.value = ''
    try {
      const entries = await promptChainsApi.list(controller.signal)
      if (controller.signal.aborted) return
      store.entries = entries
      open(entries[0])
    } catch (cause) {
      if (!controller.signal.aborted) loadError.value = apiErrorText(cause)
    } finally {
      loading.value = false
    }
  }

  async function write(action: () => Promise<void>) {
    if (busy.value) return
    busy.value = true
    error.value = ''
    try {
      await action()
    } catch (cause) {
      if (!controller.signal.aborted) error.value = apiErrorText(cause)
    } finally {
      busy.value = false
    }
  }

  function save() {
    const input = { ...draft.value, name: (copyName.value ?? name.value).trim() }
    const blank = input.nodes.findIndex(n => !n.content.trim())
    if (!input.name || !input.nodes.length || blank >= 0) {
      error.value = !input.name ? '请填写模板名称' : !input.nodes.length ? '请添加节点' : `请填写节点 ${blank + 1} 的内容`
      return
    }
    const original = copyName.value === null ? current.value : undefined
    return write(async () => {
      const saved = original
        ? await promptChainsApi.update({ ...original, ...input })
        : await promptChainsApi.create(input)
      if (controller.signal.aborted) return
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
      action: () => write(async () => {
        await promptChainsApi.remove(entry)
        if (controller.signal.aborted) return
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
    controller.abort()
    cancelConfirm()
    open()
  }, { flush: 'sync' })
  onMounted(load)
  onScopeDispose(() => controller.abort())

  return {
    store, loading, busy, error, loadError, current, name, nodes, edges, dirty, dialog, canvasKey,
    copyName, load, switchTo, save, remove, removeNode
  }
}
