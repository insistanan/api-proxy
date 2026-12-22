import { defineStore } from 'pinia'
import { computed } from 'vue'
import { useAuthEntryList } from '@/shared/composables/useAuthEntryList'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import type { PromptChain } from '@/types/prompt-library'

export const chainRecoveryKey = 'prompt-chain-editor-v1'

export const usePromptChainsStore = defineStore('prompt-chains', () => {
  const { showToast } = useToast()
  const { entries, remove, upsert } = useAuthEntryList<PromptChain>({
    prepend: true,
    onReset: () => {
      try {
        sessionStorage.removeItem(chainRecoveryKey)
      } catch (cause) {
        showToast(`清除本地草稿失败。${apiErrorText(cause)}`, 'warning')
      }
    }
  })
  const records = computed(() => entries.value.filter(entry => !entry.isTemplate))
  const templates = computed(() => entries.value.filter(entry => entry.isTemplate))

  return { entries, records, templates, remove, upsert }
})
