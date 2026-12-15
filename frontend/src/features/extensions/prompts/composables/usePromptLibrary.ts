import { runWithBusy } from '@/shared/composables/runWithBusy'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import { promptsApi } from '@/api/prompts'
import { usePromptLibraryStore } from '@/features/extensions/prompts/stores/promptLibrary'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptSnippet } from '@/types/prompt-library'
import { validatePrompt } from '@/features/extensions/prompts/utils/promptShare'

export function usePromptLibrary() {
  const store = usePromptLibraryStore(),
    { showToast } = useToast()
  const search = ref(''),
    tag = ref(''),
    loading = ref(false),
    error = ref(''),
    busy = ref(false)
  const selection = ref<string[]>([])
  const batchError = ref(''),
    auth = useAuthStore()
  const reads = useLatestLoad(loading)
  let disposed = false
  watch(
    () => auth.generation,
    () => {
      reads.invalidate()
      selection.value = []
      batchError.value = ''
    },
    { flush: 'sync' }
  )
  const tags = computed(() =>
    [...new Set(store.entries.flatMap(entry => entry.tags))].sort((a, b) => a.localeCompare(b))
  )
  const filtered = computed(() => {
    const query = search.value.trim().toLocaleLowerCase()
    return store.entries
      .filter(
        entry =>
          (!tag.value || entry.tags.includes(tag.value)) &&
          (!query ||
            [entry.title, entry.content, ...entry.tags].some(value => value.toLocaleLowerCase().includes(query)))
      )
      .sort((a, b) => Number(b.pinned) - Number(a.pinned) || b.updatedAt - a.updatedAt || a.id.localeCompare(b.id))
  })
  const selected = computed(() => store.entries.filter(entry => selection.value.includes(entry.id)))
  async function load() {
    error.value = ''
    return reads.run(
      promptsApi.list,
      entries => {
        store.entries = entries
        selection.value = selection.value.filter(id => entries.some(entry => entry.id === id))
        batchError.value = ''
      },
      cause => {
        error.value = apiErrorText(cause)
      }
    )
  }
  async function togglePin(entry: PromptSnippet) {
    if (busy.value) return
    return runWithBusy(
      busy,
      async () => {
        store.upsert(await promptsApi.update({ ...entry, pinned: !entry.pinned }))
      },
      cause => {
        showToast(apiErrorText(cause), 'error')
      }
    )
  }
  async function remove(entry: PromptSnippet) {
    if (busy.value) return
    return runWithBusy(
      busy,
      async () => {
        await promptsApi.remove(entry)
        store.remove(entry.id)
        selection.value = selection.value.filter(id => id !== entry.id)
      },
      cause => {
        showToast(apiErrorText(cause), 'error')
      }
    )
  }
  async function runBatch(
    entries: PromptSnippet[],
    verb: string,
    write: (entry: PromptSnippet) => Promise<PromptSnippet | null>
  ) {
    if (busy.value || !entries.length) return false
    const generation = auth.generation,
      targets = [...entries],
      failures: string[] = []
    const isCurrent = () => !disposed && generation === auth.generation
    let completed = 0
    busy.value = true
    batchError.value = ''
    try {
      for (const entry of targets) {
        if (!isCurrent()) return false
        try {
          const result = await write(entry)
          if (!isCurrent()) return false
          if (result) store.upsert(result)
          else store.remove(entry.id)
          selection.value = selection.value.filter(id => id !== entry.id)
          completed++
        } catch (cause) {
          if (!isCurrent()) return false
          failures.push(`${entry.title}：${apiErrorText(cause)}`)
        }
      }
      if (failures.length) {
        batchError.value = `已${verb} ${completed} 条，${failures.length} 条失败。失败项仍保持选中。\n${failures.join('\n')}`
        showToast(`批量操作有 ${failures.length} 条失败，请查看详情`, 'error')
        return false
      }
      showToast(`已${verb} ${completed} 条提示词`, 'success')
      return true
    } finally {
      busy.value = false
    }
  }
  async function removeMany(entries: PromptSnippet[]) {
    await runBatch(entries, '删除', promptsApi.remove)
  }
  async function updateTags(entries: PromptSnippet[], tags: string[]) {
    if (busy.value || !entries.length) return false
    let normalized: string[]
    try {
      normalized = validatePrompt({ ...entries[0], tags }).tags
    } catch (cause) {
      batchError.value = apiErrorText(cause)
      return false
    }
    return runBatch(entries, '更新标签', entry => promptsApi.update({ ...entry, tags: normalized }))
  }
  function selectVisible() {
    selection.value = [...new Set([...selection.value, ...filtered.value.map(entry => entry.id)])]
  }
  onMounted(load)
  onScopeDispose(() => {
    disposed = true
  })
  return {
    store,
    search,
    tag,
    loading,
    error,
    batchError,
    busy,
    selection,
    tags,
    filtered,
    selected,
    load,
    togglePin,
    remove,
    removeMany,
    updateTags,
    selectVisible
  }
}
