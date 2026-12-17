import { computed, onMounted, ref, watch } from 'vue'
import { memoApi } from '@/api/memo'
import { useMemoStore } from '@/features/memo/stores/memo'
import { statusFor } from '@/features/memo/status'
import { useAuthStore } from '@/shared/stores/auth'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useToast } from '@/shared/composables/useToast'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { MemoEntry, MemoStatus } from '@/types/memo'

export function useMemo() {
  const store = useMemoStore(),
    auth = useAuthStore()
  const search = ref(''),
    section = ref('all'),
    loading = ref(false),
    busy = ref(false),
    reloadRequired = ref(false),
    error = ref('')
  const { showToast } = useToast()
  const reads = useLatestLoad(loading),
    writes = useLatestLoad(busy)
  watch(
    () => auth.generation,
    () => {
      reads.invalidate()
      writes.invalidate()
      search.value = ''
      section.value = 'all'
      reloadRequired.value = false
      error.value = ''
    },
    { flush: 'sync' }
  )
  const categories = computed(() =>
    [
      ...new Set(store.entries.filter(entry => entry.kind === 'todo' && entry.category).map(entry => entry.category))
    ].sort()
  )
  const matched = computed(() => {
    const terms = search.value.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean)
    return store.entries
      .filter(entry => {
        const text =
          `${entry.title} ${entry.category} ${entry.content} ${statusFor(entry.status)?.title ?? ''} ${entry.attachments.map(item => item.name).join(' ')}`.toLocaleLowerCase()
        return terms.every(term => text.includes(term))
      })
      .sort((a, b) => b.updatedAt - a.updatedAt || a.id.localeCompare(b.id))
  })
  const filtered = computed(() =>
    matched.value.filter(
      entry =>
        section.value === 'all' ||
        (section.value === 'text'
          ? entry.kind === 'text'
          : entry.kind === 'todo' && (section.value === 'todo' || entry.status === section.value))
    )
  )
  function count(value: string) {
    return matched.value.filter(
      entry =>
        value === 'all' ||
        (value === 'text'
          ? entry.kind === 'text'
          : entry.kind === 'todo' && (value === 'todo' || entry.status === value))
    ).length
  }
  async function load() {
    if (loading.value || busy.value || !auth.isAuthenticated) return
    error.value = ''
    return reads.run(
      memoApi.list,
      entries => {
        store.entries = entries
        reloadRequired.value = false
      },
      cause => {
        reloadRequired.value = true
        error.value = apiErrorText(cause)
      }
    )
  }
  async function mutate<T>(
    action: (signal: AbortSignal) => Promise<T>,
    apply: (result: T) => void,
    onCommittedError?: () => void
  ) {
    if (busy.value || loading.value || reloadRequired.value || !auth.isAuthenticated) return
    const generation = auth.generation
    let committed = false
    error.value = ''
    await writes.run(action, apply, cause => {
      error.value = apiErrorText(cause)
      if (cause instanceof ApiError && cause.committed) {
        committed = true
        onCommittedError?.()
      }
    })
    if (!committed || !auth.isAuthenticated || generation !== auth.generation) return
    // 收尾警告不影响列表展示。只有重读失败时才要求刷新后再编辑。
    await reads.run(
      memoApi.list,
      entries => {
        store.entries = entries
      },
      reloadCause => {
        reloadRequired.value = true
        error.value += `；重新读取列表失败：${apiErrorText(reloadCause)}，请手动刷新`
      }
    )
  }
  function remove(entry: MemoEntry) {
    return mutate(
      signal => memoApi.remove(entry, signal),
      () => {
        store.remove(entry.id)
        showToast('卡片已删除', 'success')
      },
      () => store.remove(entry.id)
    )
  }
  async function changeStatus(entry: MemoEntry, status: MemoStatus) {
    if (!status || entry.status === status) return
    await mutate(
      signal =>
        memoApi.save(
          entry.id,
          { ...entry, status, keepAttachments: entry.attachments.map(item => item.id) },
          [],
          signal
        ),
      result => {
        store.upsert(result)
        showToast(`待办已移至「${statusFor(result.status)?.title}」`, 'success')
      }
    )
  }
  onMounted(load)
  return {
    store,
    search,
    section,
    loading,
    busy,
    error,
    reloadRequired,
    categories,
    filtered,
    count,
    load,
    remove,
    changeStatus
  }
}
