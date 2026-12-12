import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { memoApi } from '@/api/memo'
import { useAuthStore } from '@/shared/stores/auth'
import type { MemoEntry } from '@/types/memo'

export const useMemoStore = defineStore('memo', () => {
  const entries = ref<MemoEntry[]>([])
  const auth = useAuthStore()
  let loadGeneration = 0
  watch(() => auth.generation, () => { loadGeneration++; entries.value = [] }, { flush: 'sync' })
  async function load(signal?: AbortSignal) {
    const generation = ++loadGeneration
    const result = await memoApi.list(signal)
    if (generation === loadGeneration && !signal?.aborted) entries.value = result
  }
  function upsert(entry: MemoEntry) { entries.value = [...entries.value.filter(item => item.id !== entry.id), entry] }
  function remove(id: string) { entries.value = entries.value.filter(item => item.id !== id) }
  return { entries, load, upsert, remove }
})
