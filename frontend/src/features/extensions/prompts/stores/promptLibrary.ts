import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptSnippet } from '@/types/prompt-library'

export const usePromptLibraryStore = defineStore('prompt-library', () => {
  const entries = ref<PromptSnippet[]>([])
  const auth = useAuthStore()
  watch(
    () => auth.generation,
    () => {
      entries.value = []
    },
    { flush: 'sync' }
  )
  function upsert(entry: PromptSnippet) {
    entries.value = [...entries.value.filter(item => item.id !== entry.id), entry]
  }
  function remove(id: string) {
    entries.value = entries.value.filter(item => item.id !== id)
  }
  return { entries, upsert, remove }
})
