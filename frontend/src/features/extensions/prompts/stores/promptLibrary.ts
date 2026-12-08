import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { promptsApi } from '@/api/prompts'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptSnippet } from '@/types/prompt-library'

export const usePromptLibraryStore = defineStore('prompt-library', () => {
  const entries = ref<PromptSnippet[]>([])
  const auth = useAuthStore()
  let loadGeneration = 0
  watch(() => auth.generation, () => { loadGeneration++; entries.value = [] }, { flush: 'sync' })
  async function load(signal?: AbortSignal) {
    const generation = ++loadGeneration
    const result = await promptsApi.list(signal)
    if (generation === loadGeneration && !signal?.aborted) entries.value = result
  }
  function upsert(entry: PromptSnippet) {
    entries.value = [...entries.value.filter(item => item.id !== entry.id), entry]
  }
  function remove(id: string) { entries.value = entries.value.filter(item => item.id !== id) }
  return { entries, load, upsert, remove }
})
