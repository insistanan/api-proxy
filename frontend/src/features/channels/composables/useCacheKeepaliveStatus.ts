import { onScopeDispose, ref, shallowRef } from 'vue'
import { apiRequest } from '@/shared/services/http'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { CacheKeepaliveStatus } from '@/types/channel'

interface KeepaliveStatus {
  paused: boolean
  sessions: CacheKeepaliveStatus[]
  capacityRejections: number
}

export function useCacheKeepaliveStatus() {
  const result = shallowRef<KeepaliveStatus>()
  const loading = ref(false)
  const error = ref('')
  const reads = useLatestLoad(loading)
  const cancel = reads.invalidate

  function reset() {
    cancel()
    result.value = undefined
    error.value = ''
  }

  async function load(channelId: string, timeoutMs?: number) {
    error.value = ''
    const timeout = timeoutMs === undefined ? undefined : AbortSignal.timeout(timeoutMs)
    let completed = false
    await reads.run(
      signal =>
        apiRequest<KeepaliveStatus>('/channels/' + encodeURIComponent(channelId) + '/cache-keepalive', {
          signal: timeout ? AbortSignal.any([signal, timeout]) : signal
        }),
      status => {
        result.value = status
        completed = true
      },
      cause => {
        completed = true
        error.value = timeout?.aborted
          ? '读取保活状态超时'
          : cause instanceof Error
            ? cause.message
            : '读取保活状态失败'
      }
    )
    return completed
  }

  onScopeDispose(cancel)
  return { result, loading, error, load, reset, cancel }
}
