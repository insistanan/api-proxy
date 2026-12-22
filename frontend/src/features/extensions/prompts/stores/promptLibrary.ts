import { defineStore } from 'pinia'
import { useAuthEntryList } from '@/shared/composables/useAuthEntryList'
import type { PromptSnippet } from '@/types/prompt-library'

export const usePromptLibraryStore = defineStore('prompt-library', () => useAuthEntryList<PromptSnippet>())
