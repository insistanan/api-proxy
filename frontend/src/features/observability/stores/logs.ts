// 日志状态唯一来源：稳定会话选择、摘要分页和有界详情缓存；正文不持久化到浏览器。
import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import { observabilityApi } from '@/api/observability'
import type { LogAPIType, LogConversationSummary, LogStorageStatus, SystemLogDetail, SystemLogSummary } from '@/types/logs'
import { logConversationKey } from '@/features/observability/utils/logConversation'

const MAX_CACHE_BYTES = 16 * 1024 * 1024
const MAX_CACHE_ENTRIES = 40
const DETAIL_TTL_MS = 30_000

function isActiveStatus(status?: string) {
  return status === 'processing' || status === 'retrying'
}

function estimateDetailBytes(detail: SystemLogDetail) {
  // 正文和头部直接计 UTF-16 长度，避免为了估算大小再复制整份详情。
  const metadata = [detail.requestLogs || [], detail.summary, detail.contexts || [], detail.toolLinks || {}]
  const metadataChars = metadata.reduce<number>((sum, value) => sum + JSON.stringify(value).length, 0)
  const trafficBytes = detail.trafficLogs.reduce((sum, log) =>
    sum + 512 + 2 * ((log.body?.length || 0) + (log.headers?.length || 0) + (log.url?.length || 0)), 0)
  return 2048 + 2 * metadataChars + trafficBytes
}

export function summaryVersion(summary: SystemLogSummary): string {
  return JSON.stringify([summary.unixMilli, summary.startedAt, summary.endedAt, summary.durationMs, summary.status, summary.statusCode, summary.clientStatusCode, summary.phases, summary.missingPhases, summary.stream, summary.truncated, summary.channelName, summary.model, summary.client, summary.apiType, summary.conversationId, summary.requestHash, summary.errorType, summary.errorMessage, summary.promptPreview, summary.clientFamily, summary.identitySource, summary.context, summary.compactionKind, summary.compactionEvidence])
}

export function conversationVersion(group: LogConversationSummary | null): string {
  return group ? JSON.stringify([group.latest.requestId, group.requestCount, summaryVersion(group.latest)]) : ''
}

// 有界详情缓存：按字节与条数淘汰；relatedVersion 由调用方按当前选中会话计算，currentLifetime 变化后丢弃迟到响应。
function createDetailCache(relatedVersionFor: (summary?: SystemLogSummary) => string, currentLifetime: () => number) {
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
    if (!force && cached && entry && entry.relatedVersion === relatedVersion && Date.now() - entry.loadedAt < DETAIL_TTL_MS) {
      const unchanged = summary ? summaryVersion(cached.summary) === version : !isActiveStatus(cached.summary.status)
      if (unchanged) return cached
    }
    const inFlight = pending.get(id)
    if (!force && inFlight && inFlight.relatedVersion === relatedVersion && (!version || inFlight.version === version)) return inFlight.promise
    const epoch = currentLifetime()
    const isCurrent = () => epoch === currentLifetime() && pending.get(id)?.promise === promise
    const promise: Promise<SystemLogDetail> = observabilityApi.getSystemLog(id).then(detail => {
      if (isCurrent()) {
        cacheDetail(detail, relatedVersion)
        delete detailErrors.value[id]
      }
      return detail
    }).catch((error: unknown) => {
      if (isCurrent()) detailErrors.value[id] = error instanceof Error ? error.message : '读取请求详情失败'
      throw error
    }).finally(() => { if (pending.get(id)?.promise === promise) pending.delete(id) })
    pending.set(id, { version, relatedVersion, promise })
    return promise
  }

  return { details, detailErrors, loadDetail, clearDetailCache, clearConversationDetails }
}

// 日志存储状态与清理：维护期间删除过正文或行时清空详情缓存；清理成功后由 reset 重置会话状态。
function createLogStorage(clearDetailCache: () => void, reset: () => void) {
  const storage = shallowRef<LogStorageStatus | null>(null)
  const storageLoading = ref(false)
  const storageError = ref('')
  const purging = ref(false)
  const compactionError = ref('')
  let storageRevision = 0

  async function loadStorageStatus() {
    const revision = ++storageRevision
    storageLoading.value = true
    try {
      const next = await observabilityApi.getLogStorageStatus()
      if (revision !== storageRevision) return
      if (storage.value && (next.maintenance.expiredBodies !== storage.value.maintenance.expiredBodies || next.maintenance.deletedRows !== storage.value.maintenance.deletedRows)) {
        clearDetailCache()
      }
      storage.value = next
      storageError.value = ''
    } catch (error) {
      if (revision === storageRevision) storageError.value = error instanceof Error ? error.message : '读取日志存储状态失败'
    } finally { if (revision === storageRevision) storageLoading.value = false }
  }

  async function purgeLogs(scope: Parameters<typeof observabilityApi.purgeLogs>[0]) {
    if (purging.value) throw new Error('日志正在清理，请等待完成。')
    purging.value = true
    try {
      const { success, purged } = await observabilityApi.purgeLogs(scope)
      if (!success) throw new Error('日志清理未完成，请刷新存储状态。')
      reset()
      compactionError.value = purged.compactionError || ''
      return purged.deletedAppLogs + purged.deletedTrafficLogs + purged.deletedRequestLogs
    } finally {
      purging.value = false
      void loadStorageStatus()
    }
  }

  async function retryCompaction() {
    if (purging.value) return
    try {
      await purgeLogs({ scope: 'compact' })
    } catch (error) {
      compactionError.value = error instanceof Error ? error.message : '压缩失败'
    }
  }

  return { storage, storageLoading, storageError, purging, compactionError, loadStorageStatus, purgeLogs, retryCompaction }
}

export function createLogsState() {
  const typeFilter = ref<LogAPIType | ''>('')
  const searchFilter = ref('')
  const statusFilter = ref('')
  const fromFilter = ref('')
  const toFilter = ref('')
  const totalConversations = ref<number | null>(null)
  const conversations = shallowRef<LogConversationSummary[]>([])
  const nextConversationCursor = ref('')
  const selectedKey = ref('')
  const selectedConversation = shallowRef<LogConversationSummary | null>(null)
  const requests = shallowRef<SystemLogSummary[]>([])
  const nextRequestCursor = ref('')
  const anchored = ref(false)
  const listLoading = ref(false)
  const roundsLoading = ref(false)
  const listError = ref('')
  const roundsError = ref('')
  let listRevision = 0
  let roundsRevision = 0
  let selectionRevision = 0
  let lifetime = 0
  const { details, detailErrors, loadDetail, clearDetailCache, clearConversationDetails } = createDetailCache(
    summary => summary && logConversationKey(summary) === selectedKey.value ? conversationVersion(selectedConversation.value) : '',
    () => lifetime
  )
  const { storage, storageLoading, storageError, purging, compactionError, loadStorageStatus, purgeLogs, retryCompaction } = createLogStorage(clearDetailCache, () => reset())

  const active = computed(() => conversations.value.some(group => isActiveStatus(group.latest.status)))

  async function loadConversations(more = false) {
    const revision = ++listRevision
    listLoading.value = true
    listError.value = ''
    try {
      const page = await observabilityApi.getLogConversations({ type: typeFilter.value, q: searchFilter.value, status: statusFilter.value, from: fromFilter.value, to: toFilter.value, cursor: more ? nextConversationCursor.value : undefined, limit: 50 })
      if (revision !== listRevision) return
      // 首屏明确为空时，清掉已删除日志的选择与正文，避免继续钉住旧会话。
      if (!more && page.conversations.length === 0 && !page.nextCursor) { reset(); totalConversations.value = page.total ?? 0; return }
      if (!more || page.conversations.length) totalConversations.value = page.total ?? null
      const merged = new Map((more ? conversations.value : []).map(group => [group.key, group]))
      page.conversations.forEach(group => merged.set(group.key, group))
      if (!more && !searchFilter.value && !statusFilter.value && !fromFilter.value && !toFilter.value && selectedConversation.value && !merged.has(selectedKey.value)) merged.set(selectedKey.value, selectedConversation.value)
      conversations.value = Array.from(merged.values()).sort((a, b) => b.latest.unixMilli - a.latest.unixMilli || a.key.localeCompare(b.key))
      nextConversationCursor.value = page.nextCursor || ''
      selectedConversation.value = merged.get(selectedKey.value) || selectedConversation.value
    } catch (error) {
      if (revision === listRevision) listError.value = error instanceof Error ? error.message : '加载会话列表失败'
    } finally { if (revision === listRevision) listLoading.value = false }
  }

  function setSelection(group: LogConversationSummary | null) {
    selectedKey.value = group?.key ?? ''
    selectedConversation.value = group
    requests.value = []
    nextRequestCursor.value = ''
    anchored.value = false
  }

  async function loadRounds(options: { more?: boolean; anchor?: string; latest?: boolean } = {}) {
    const key = selectedKey.value
    if (!key) return
    const revision = ++roundsRevision
    const initial = requests.value.length === 0
    roundsLoading.value = true
    roundsError.value = ''
    try {
      const page = await observabilityApi.getLogConversationRequests({ key, before: options.more ? nextRequestCursor.value : undefined, anchor: options.anchor, limit: 20 })
      if (revision !== roundsRevision || key !== selectedKey.value) return
      if (!options.more && !options.anchor && page.logs.length === 0) {
        selectionRevision++
        conversations.value = conversations.value.filter(group => group.key !== key)
        setSelection(null)
        clearConversationDetails(key)
        return
      }
      const replace = Boolean(options.anchor || options.latest)
      const merged = new Map((replace ? [] : requests.value).map(summary => [summary.requestId, summary]))
      page.logs.forEach(summary => merged.set(summary.requestId, summary))
      requests.value = Array.from(merged.values()).sort((a, b) => (a.startedAt || a.unixMilli) - (b.startedAt || b.unixMilli) || a.requestId.localeCompare(b.requestId))
      if (options.more || replace || initial) nextRequestCursor.value = page.nextCursor || ''
      if (options.anchor) anchored.value = true
      if (options.latest) anchored.value = false
    } catch (error) {
      if (revision === roundsRevision) roundsError.value = error instanceof Error ? error.message : '加载会话调用失败'
    } finally { if (revision === roundsRevision) roundsLoading.value = false }
  }

  async function chooseConversation(group: LogConversationSummary) {
    if (selectedKey.value === group.key) return
    roundsRevision++
    setSelection(group)
    await loadRounds({ latest: true })
  }

  async function selectConversation(group: LogConversationSummary) {
    selectionRevision++
    await chooseConversation(group)
  }

  async function locateRequest(id: string) {
    const epoch = lifetime
    const selection = ++selectionRevision
    const detail = await loadDetail(id)
    if (epoch !== lifetime || selection !== selectionRevision) return
    const key = logConversationKey(detail.summary)
    const group = conversations.value.find(item => item.key === key) || { key, latest: detail.summary, requestCount: 1 }
    if (key !== selectedKey.value) await chooseConversation(group)
    if (epoch !== lifetime || selection !== selectionRevision || key !== selectedKey.value) return
    if (!requests.value.some(summary => summary.requestId === id)) await loadRounds({ anchor: id })
  }

  async function refresh() {
    await loadConversations()
    if (selectedKey.value && !anchored.value) await loadRounds()
  }

  function reset() {
    compactionError.value = ''
    lifetime++
    selectionRevision++
    listRevision++
    roundsRevision++
    clearDetailCache()
    detailErrors.value = {}
    conversations.value = []
    setSelection(null)
    nextConversationCursor.value = ''
    totalConversations.value = null
    listLoading.value = false
    roundsLoading.value = false
    listError.value = ''
    roundsError.value = ''
  }

  return { typeFilter, searchFilter, statusFilter, fromFilter, toFilter, totalConversations, conversations, nextConversationCursor, selectedKey, selectedConversation, requests, nextRequestCursor, anchored, listLoading, roundsLoading, listError, roundsError, details, detailErrors, active, storage, storageLoading, storageError, purging, compactionError, retryCompaction, purgeLogs, loadStorageStatus, loadDetail, loadConversations, loadRounds, selectConversation, locateRequest, refresh, reset }
}

export const useLogsStore = defineStore('logs', createLogsState)
