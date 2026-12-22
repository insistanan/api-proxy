import { ref, watch, type Ref } from 'vue'
import { useAuthStore } from '@/shared/stores/auth'

export interface AuthEntryListOptions {
  /** 新条目是否插到列表头部（默认追加到末尾）。 */
  prepend?: boolean
  /** 认证会话切换清空列表后的附加清理回调。 */
  onReset?: () => void
}

export function useAuthEntryList<T extends { id: string }>(options: AuthEntryListOptions = {}) {
  const entries = ref<T[]>([]) as Ref<T[]>
  const auth = useAuthStore()
  watch(
    () => auth.generation,
    () => {
      entries.value = []
      options.onReset?.()
    },
    { flush: 'sync' }
  )

  function upsert(entry: T) {
    const rest = entries.value.filter(item => item.id !== entry.id)
    entries.value = options.prepend ? [entry, ...rest] : [...rest, entry]
  }

  function remove(id: string) {
    entries.value = entries.value.filter(item => item.id !== id)
  }

  return { entries, upsert, remove }
}
