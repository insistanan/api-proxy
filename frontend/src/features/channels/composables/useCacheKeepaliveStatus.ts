import { onScopeDispose, ref, shallowRef } from 'vue'
import { apiRequest } from '@/shared/services/http'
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
  let request: AbortController | undefined

  function cancel() {
    request?.abort()
    request = undefined
    loading.value = false
  }

  function reset() {
    cancel()
    result.value = undefined
    error.value = ''
  }

  async function load(channelId: string, timeoutMs?: number) {
    cancel()
    const current = request = new AbortController()
    loading.value = true
    error.value = ''
    let timedOut = false
    const timeout = timeoutMs === undefined ? undefined : setTimeout(() => {
      timedOut = true
      current.abort()
    }, timeoutMs)
    try {
      const status = await apiRequest<KeepaliveStatus>('/channels/' + encodeURIComponent(channelId) + '/cache-keepalive', { signal: current.signal })
      if (request !== current) return false
      result.value = status
    } catch (cause) {
      if (request !== current) return false
      error.value = timedOut ? '读取保活状态超时' : cause instanceof Error ? cause.message : '读取保活状态失败'
    } finally {
      clearTimeout(timeout)
      if (request === current) {
        request = undefined
        loading.value = false
      }
    }
    return true
  }

  onScopeDispose(cancel)
  return { result, loading, error, load, reset, cancel }
}
