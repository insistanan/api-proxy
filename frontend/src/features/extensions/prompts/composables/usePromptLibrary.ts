import { runWithBusy } from '@/shared/composables/runWithBusy'
import { computed, onMounted, onScopeDispose, ref } from 'vue'
import { promptsApi } from '@/api/prompts'
import { usePromptLibraryStore } from '@/features/extensions/prompts/stores/promptLibrary'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import type { PromptSnippet } from '@/types/prompt-library'

export function usePromptLibrary() {
  const store = usePromptLibraryStore(), { showToast } = useToast()
  const search = ref(''), tag = ref(''), loading = ref(false), error = ref(''), busy = ref(false)
  const selection = ref<string[]>([])
  let controller = new AbortController()
  const tags = computed(() => [...new Set(store.entries.flatMap(entry => entry.tags))].sort((a, b) => a.localeCompare(b)))
  const filtered = computed(() => {
    const query = search.value.trim().toLocaleLowerCase()
    return store.entries.filter(entry => (!tag.value || entry.tags.includes(tag.value)) && (!query || [entry.title, entry.content, ...entry.tags].some(value => value.toLocaleLowerCase().includes(query))))
      .sort((a, b) => Number(b.pinned) - Number(a.pinned) || b.updatedAt - a.updatedAt || a.id.localeCompare(b.id))
  })
  const selected = computed(() => store.entries.filter(entry => selection.value.includes(entry.id)))
  async function load() {
    controller.abort()
    const request = new AbortController()
    controller = request
    loading.value = true; error.value = ''
    try { await store.load(request.signal) }
    catch (cause) { if (!request.signal.aborted) error.value = apiErrorText(cause) }
    finally { if (controller === request) loading.value = false }
  }
  async function togglePin(entry: PromptSnippet) {
    if (busy.value) return
    return runWithBusy(busy, async () => { store.upsert(await promptsApi.update({ ...entry, pinned: !entry.pinned })) }, (cause) => { showToast(apiErrorText(cause), 'error') })
  }
  async function remove(entry: PromptSnippet) {
    return runWithBusy(busy, async () => { await promptsApi.remove(entry); store.remove(entry.id); selection.value = selection.value.filter(id => id !== entry.id) }, (cause) => { showToast(apiErrorText(cause), 'error') })
  }
  function selectVisible() {
    selection.value = [...new Set([...selection.value, ...filtered.value.map(entry => entry.id)])]
  }
  onMounted(load)
  onScopeDispose(() => controller.abort())
  return { store, search, tag, loading, error, busy, selection, tags, filtered, selected, load, togglePin, remove, selectVisible }
}
