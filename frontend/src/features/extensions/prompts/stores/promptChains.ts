import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import type { PromptChain } from '@/types/prompt-library'

export const chainRecoveryKey = 'prompt-chain-editor-v1'

export const usePromptChainsStore = defineStore('prompt-chains', () => {
  const entries = ref<PromptChain[]>([])
  const auth = useAuthStore()
  const { showToast } = useToast()
  watch(() => auth.generation, () => {
    entries.value = []
    try {
      sessionStorage.removeItem(chainRecoveryKey)
    } catch (cause) {
      showToast(`清除本地草稿失败。${apiErrorText(cause)}`, 'warning')
    }
  }, { flush: 'sync' })

  function remove(id: string) {
    entries.value = entries.value.filter(item => item.id !== id)
  }

  function upsert(entry: PromptChain) {
    remove(entry.id)
    entries.value.unshift(entry)
  }

  return { entries, remove, upsert }
})
