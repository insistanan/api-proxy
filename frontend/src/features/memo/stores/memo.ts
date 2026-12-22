import { defineStore } from 'pinia'
import { useAuthEntryList } from '@/shared/composables/useAuthEntryList'
import type { MemoEntry } from '@/types/memo'

export const useMemoStore = defineStore('memo', () => useAuthEntryList<MemoEntry>())
