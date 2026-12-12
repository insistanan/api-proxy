import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import { memoApi } from '@/api/memo'
import { useMemoStore } from '@/features/memo/stores/memo'
import { statusFor } from '@/features/memo/status'
import { useAuthStore } from '@/shared/stores/auth'
import { apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import type { MemoEntry, MemoStatus } from '@/types/memo'

export function useMemo() {
  const store = useMemoStore(), auth = useAuthStore()
  const search = ref(''), section = ref('all'), loading = ref(false), busy = ref(false), error = ref('')
  const { showToast } = useToast()
  let controller = new AbortController(), disposed = false
  const current = () => !disposed && !controller.signal.aborted && auth.isAuthenticated
  watch(() => auth.generation, () => {
    controller.abort(); controller = new AbortController()
    search.value = ''; section.value = 'all'; error.value = ''; loading.value = false; busy.value = false
  }, { flush: 'sync' })
  const categories = computed(() => [...new Set(store.entries.filter(entry => entry.kind === 'todo' && entry.category).map(entry => entry.category))].sort())
  const matched = computed(() => {
    const terms = search.value.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean)
    return store.entries.filter(entry => {
      const text = `${entry.title} ${entry.category} ${entry.content} ${statusFor(entry.status)?.title ?? ''} ${entry.attachments.map(item => item.name).join(' ')}`.toLocaleLowerCase()
      return terms.every(term => text.includes(term))
    }).sort((a, b) => b.updatedAt - a.updatedAt || a.id.localeCompare(b.id))
  })
  const filtered = computed(() => matched.value.filter(entry => section.value === 'all' || (section.value === 'text' ? entry.kind === 'text' : entry.kind === 'todo' && (section.value === 'todo' || entry.status === section.value))))
  function count(value: string) { return matched.value.filter(entry => value === 'all' || (value === 'text' ? entry.kind === 'text' : entry.kind === 'todo' && (value === 'todo' || entry.status === value))).length }
  async function load() {
    if (loading.value || busy.value || !current()) return
    loading.value = true; error.value = ''
    const signal = controller.signal
    try { await store.load(signal) }
    catch (cause) { if (!signal.aborted && current()) error.value = apiErrorText(cause) }
    finally { if (!signal.aborted) loading.value = false }
  }
  async function mutate(action: (signal: AbortSignal) => Promise<void>) {
    if (busy.value || loading.value || !current()) return
    busy.value = true; error.value = ''
    const signal = controller.signal
    try { await action(signal) }
    catch (cause) { if (!signal.aborted && current()) error.value = apiErrorText(cause) }
    finally { if (!signal.aborted) busy.value = false }
  }
  async function remove(entry: MemoEntry) {
    await mutate(async signal => {
      await memoApi.remove(entry, signal)
      if (signal.aborted) return
      store.remove(entry.id); showToast('卡片已删除', 'success')
    })
  }
  async function changeStatus(entry: MemoEntry, status: MemoStatus) {
    if (!status || entry.status === status) return
    await mutate(async signal => {
      const result = await memoApi.save(entry.id, { ...entry, status, keepAttachments: entry.attachments.map(item => item.id) }, [], signal)
      if (signal.aborted) return
      store.upsert(result); showToast(`待办已移至「${statusFor(result.status)?.title}」`, 'success')
    })
  }
  onMounted(load)
  onScopeDispose(() => { disposed = true; controller.abort() })
  return { store, search, section, loading, busy, error, categories, filtered, count, load, remove, changeStatus }
}
