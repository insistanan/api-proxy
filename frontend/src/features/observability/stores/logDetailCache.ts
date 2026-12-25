// 有界详情缓存：按字节与条数淘汰；relatedVersion 由调用方按当前选中会话计算，currentLifetime 变化后丢弃迟到响应。
import { ref, shallowRef } from 'vue'
import { observabilityApi } from '@/api/observability'
import type { SystemLogDetail, SystemLogSummary } from '@/types/logs'
import { logConversationKey } from '@/features/observability/utils/logConversation'
import { isActiveStatus, summaryVersion } from '@/features/observability/utils/logSummary'
import { errorMessage } from '@/shared/utils/errors'

const MAX_CACHE_BYTES = 16 * 1024 * 1024
const MAX_CACHE_ENTRIES = 40
const DETAIL_TTL_MS = 30_000

function estimateDetailBytes(detail: SystemLogDetail) {
  // 正文和头部直接计 UTF-16 长度，避免为了估算大小再复制整份详情。
  const metadata = [detail.requestLogs || [], detail.summary, detail.contexts || [], detail.toolLinks || {}]
  const metadataChars = metadata.reduce<number>((sum, value) => sum + JSON.stringify(value).length, 0)
  const trafficBytes = detail.trafficLogs.reduce(
    (sum, log) => sum + 512 + 2 * ((log.body?.length || 0) + (log.headers?.length || 0) + (log.url?.length || 0)),
    0
  )
  return 2048 + 2 * metadataChars + trafficBytes
}

export function createDetailCache(
  relatedVersionFor: (summary?: SystemLogSummary) => string,
  currentLifetime: () => number
) {
  const details = shallowRef<Record<string, SystemLogDetail>>({})
  const detailErrors = ref<Record<string, string>>({})
  // 非响应式的请求句柄与缓存记账，不承载 UI 状态。
  const pending = new Map<string, { version: string; relatedVersion: string; promise: Promise<SystemLogDetail> }>()
  const cacheEntries = new Map<string, { bytes: number; loadedAt: number; relatedVersion: string }>()
  let cacheBytes = 0

  function forgetCacheEntry(id: string) {
    const entry = cacheEntries.get(id)
    if (!entry) return
    cacheBytes -= entry.bytes
    cacheEntries.delete(id)
  }

  function clearDetailCache() {
    pending.clear()
    cacheEntries.clear()
    cacheBytes = 0
    details.value = {}
  }

  function clearConversationDetails(key: string) {
    const remaining = { ...details.value }
    for (const [id, detail] of Object.entries(remaining)) {
      if (logConversationKey(detail.summary) !== key) continue
      delete remaining[id]
      forgetCacheEntry(id)
      pending.delete(id)
      delete detailErrors.value[id]
    }
    details.value = remaining
  }

  function cacheDetail(detail: SystemLogDetail, relatedVersion: string) {
    const id = detail.requestId
    const bytes = estimateDetailBytes(detail)
    if (bytes > MAX_CACHE_BYTES) throw new Error('单次请求详情超过 16 MiB 浏览器缓存预算，请使用 CLI 查询。')
    forgetCacheEntry(id)
    cacheEntries.set(id, { bytes, loadedAt: Date.now(), relatedVersion })
    cacheBytes += bytes
    const next = { ...details.value, [id]: detail }
    for (const key of cacheEntries.keys()) {
      if (cacheBytes <= MAX_CACHE_BYTES && cacheEntries.size <= MAX_CACHE_ENTRIES) break
      forgetCacheEntry(key)
      delete next[key]
    }
    details.value = next
  }

  async function loadDetail(id: string, summary?: SystemLogSummary, force = false): Promise<SystemLogDetail> {
    const cached = details.value[id]
    const entry = cacheEntries.get(id)
    const version = summary ? summaryVersion(summary) : ''
    const relatedVersion = relatedVersionFor(summary || cached?.summary)
    if (
      !force &&
      cached &&
      entry &&
      entry.relatedVersion === relatedVersion &&
      Date.now() - entry.loadedAt < DETAIL_TTL_MS
    ) {
      const unchanged = summary ? summaryVersion(cached.summary) === version : !isActiveStatus(cached.summary.status)
      if (unchanged) return cached
    }
    const inFlight = pending.get(id)
    if (!force && inFlight && inFlight.relatedVersion === relatedVersion && (!version || inFlight.version === version))
      return inFlight.promise
    const epoch = currentLifetime()
    const isCurrent = () => epoch === currentLifetime() && pending.get(id)?.promise === promise
    const promise: Promise<SystemLogDetail> = observabilityApi
      .getSystemLog(id)
      .then(detail => {
        if (isCurrent()) {
          cacheDetail(detail, relatedVersion)
          delete detailErrors.value[id]
        }
        return detail
      })
      .catch((error: unknown) => {
        if (isCurrent()) detailErrors.value[id] = errorMessage(error, '读取请求详情失败')
        throw error
      })
      .finally(() => {
        if (pending.get(id)?.promise === promise) pending.delete(id)
      })
    pending.set(id, { version, relatedVersion, promise })
    return promise
  }

  return { details, detailErrors, loadDetail, clearDetailCache, clearConversationDetails }
}
