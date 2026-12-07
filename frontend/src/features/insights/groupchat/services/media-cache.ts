import { groupchat } from '@/features/insights/groupchat/services/chat'

// 群聊图片按 ID 不可变，同一张图（如头像）在列表里反复出现时只请求一次；认证会话变化后整体作废。
const cache = new Map<string, Promise<string>>()
let cachedGeneration = -1

export function loadMediaUrl(id: string, generation: number): Promise<string> {
  if (generation !== cachedGeneration) {
    for (const entry of cache.values()) void entry.then(URL.revokeObjectURL, () => undefined)
    cache.clear()
    cachedGeneration = generation
  }
  let entry = cache.get(id)
  if (!entry) {
    entry = groupchat.media(id).then(async response => URL.createObjectURL(await response.blob()))
    // 失败不缓存，下次出现时可以重试。
    entry.catch(() => { if (cache.get(id) === entry) cache.delete(id) })
    cache.set(id, entry)
  }
  return entry
}
