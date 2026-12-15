import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'
import type { MemoEntry } from '@/types/memo'

export const useMemoStore = defineStore('memo', () => {
  const entries = ref<MemoEntry[]>([])
  const auth = useAuthStore()
  watch(
    () => auth.generation,
    () => {
      entries.value = []
    },
    { flush: 'sync' }
  )
  function upsert(entry: MemoEntry) {
    entries.value = [...entries.value.filter(item => item.id !== entry.id), entry]
  }
  function remove(id: string) {
    entries.value = entries.value.filter(item => item.id !== id)
  }
  return { entries, upsert, remove }
})
