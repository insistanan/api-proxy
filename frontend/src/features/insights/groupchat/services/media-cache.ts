import { useAuthStore } from '@/shared/stores/auth'
import { groupchat } from '@/features/insights/groupchat/services/chat'

// 群聊图片按 ID 不可变，同一张图（如头像）在列表里反复出现时只请求一次；认证会话变化后整体作废。
const cache = new Map<string, Promise<string>>()
let cachedGeneration = -1

function clearCache() {
  for (const entry of cache.values()) void entry.then(URL.revokeObjectURL, () => undefined)
  cache.clear()
  cachedGeneration = -1
}

export function loadMediaUrl(id: string, generation: number): Promise<string> {
  const auth = useAuthStore()
  if (generation !== auth.generation) return Promise.reject(new DOMException('认证会话已更改', 'AbortError'))
  const signal = auth.requestSignal
  if (generation !== cachedGeneration) {
    clearCache()
    cachedGeneration = generation
    signal.addEventListener('abort', clearCache, { once: true })
  }
  let entry = cache.get(id)
  if (!entry) {
    entry = groupchat.media(id, signal).then(blob => {
      signal.throwIfAborted()
      return URL.createObjectURL(blob)
    })
    // 失败不缓存，下次出现时可以重试。
    entry.catch(() => {
      if (cache.get(id) === entry) cache.delete(id)
    })
    cache.set(id, entry)
  }
  return entry
}
