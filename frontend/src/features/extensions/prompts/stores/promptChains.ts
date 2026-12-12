import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import type { PromptChain } from '@/types/prompt-library'

export const usePromptChainsStore = defineStore('prompt-chains', () => {
  const entries = ref<PromptChain[]>([])
  const auth = useAuthStore()
  watch(() => auth.generation, () => { entries.value = [] }, { flush: 'sync' })

  function remove(id: string) {
    entries.value = entries.value.filter(item => item.id !== id)
  }

  function upsert(entry: PromptChain) {
    remove(entry.id)
    entries.value.unshift(entry)
  }

  return { entries, remove, upsert }
})
