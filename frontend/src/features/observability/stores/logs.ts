// 日志状态唯一来源：稳定会话选择、摘要分页和有界详情缓存；正文不持久化到浏览器。
import { computed, ref, shallowRef, type Ref, type ShallowRef } from 'vue'
import { defineStore } from 'pinia'
import { observabilityApi } from '@/api/observability'
import type { LogAPIType, LogConversationSummary, SystemLogSummary } from '@/types/logs'
import { logConversationKey } from '@/features/observability/utils/logConversation'
import {
  conversationVersion,
  isActiveStatus,
  mergeConversationList,
  mergeRequestRounds
} from '@/features/observability/utils/logSummary'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { errorMessage } from '@/shared/utils/errors'
import { createDetailCache } from '@/features/observability/stores/logDetailCache'
import { createLogStorage } from '@/features/observability/stores/logStorage'

function createConversationListLoader(ctx: {
  typeFilter: Ref<LogAPIType | ''>
  searchFilter: Ref<string>
  statusFilter: Ref<string>
  fromFilter: Ref<string>
  toFilter: Ref<string>
  totalConversations: Ref<number | null>
  conversations: ShallowRef<LogConversationSummary[]>
  nextConversationCursor: Ref<string>
  selectedKey: Ref<string>
  selectedConversation: ShallowRef<LogConversationSummary | null>
  listError: Ref<string>
  listReads: ReturnType<typeof useLatestLoad>
  reset: () => void
}) {
  return function loadConversations(more = false) {
    ctx.listError.value = ''
    return ctx.listReads.run(
      signal =>
        observabilityApi.getLogConversations(
          {
            type: ctx.typeFilter.value,
            q: ctx.searchFilter.value,
            status: ctx.statusFilter.value,
            from: ctx.fromFilter.value,
            to: ctx.toFilter.value,
            cursor: more ? ctx.nextConversationCursor.value : undefined,
            limit: 50
          },
          signal
        ),
      page => {
        // 首屏明确为空时，清掉已删除日志的选择与正文，避免继续钉住旧会话。
        if (!more && page.conversations.length === 0 && !page.nextCursor) {
          ctx.reset()
          ctx.totalConversations.value = page.total ?? 0
          return
        }
        if (!more || page.conversations.length) ctx.totalConversations.value = page.total ?? null
        const unfiltered =
          !more && !ctx.searchFilter.value && !ctx.statusFilter.value && !ctx.fromFilter.value && !ctx.toFilter.value
        const { list, merged } = mergeConversationList(
          ctx.conversations.value,
          page.conversations,
          unfiltered ? ctx.selectedConversation.value : null,
          more
        )
        ctx.conversations.value = list
        ctx.nextConversationCursor.value = page.nextCursor || ''
        ctx.selectedConversation.value = merged.get(ctx.selectedKey.value) || ctx.selectedConversation.value
      },
      error => {
        ctx.listError.value = errorMessage(error, '加载会话列表失败')
      }
    )
  }
}

function createConversationRoundsLoader(ctx: {
  selectedKey: Ref<string>
  conversations: ShallowRef<LogConversationSummary[]>
  requests: ShallowRef<SystemLogSummary[]>
  nextRequestCursor: Ref<string>
  anchored: Ref<boolean>
  roundsError: Ref<string>
  roundsReads: ReturnType<typeof useLatestLoad>
  bumpSelection: () => void
  setSelection: (group: LogConversationSummary | null) => void
  clearConversationDetails: (key: string) => void
}) {
  return async function loadRounds(options: { more?: boolean; anchor?: string; latest?: boolean } = {}) {
    const key = ctx.selectedKey.value
    if (!key) return
    const initial = ctx.requests.value.length === 0
    ctx.roundsError.value = ''
    return ctx.roundsReads.run(
      signal =>
        observabilityApi.getLogConversationRequests(
          {
            key,
            before: options.more ? ctx.nextRequestCursor.value : undefined,
            anchor: options.anchor,
            limit: 20
          },
          signal
        ),
      page => {
        if (key !== ctx.selectedKey.value) return
        if (!options.more && !options.anchor && page.logs.length === 0) {
          ctx.bumpSelection()
          ctx.conversations.value = ctx.conversations.value.filter(group => group.key !== key)
          ctx.setSelection(null)
          ctx.clearConversationDetails(key)
          return
        }
        const replace = Boolean(options.anchor || options.latest)
        ctx.requests.value = mergeRequestRounds(ctx.requests.value, page.logs, replace)
        if (options.more || replace || initial) ctx.nextRequestCursor.value = page.nextCursor || ''
        if (options.anchor) ctx.anchored.value = true
        if (options.latest) ctx.anchored.value = false
      },
      error => {
        ctx.roundsError.value = errorMessage(error, '加载会话调用失败')
      }
    )
  }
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
  const listReads = useLatestLoad(listLoading),
    roundsReads = useLatestLoad(roundsLoading)
  let selectionRevision = 0
  let lifetime = 0
  const { details, detailErrors, loadDetail, clearDetailCache, clearConversationDetails } = createDetailCache(
    summary =>
      summary && logConversationKey(summary) === selectedKey.value
        ? conversationVersion(selectedConversation.value)
        : '',
    () => lifetime
  )
  const storageState = createLogStorage(clearDetailCache, () => reset())

  const active = computed(() => conversations.value.some(group => isActiveStatus(group.latest.status)))

  const loadConversations = createConversationListLoader({
    typeFilter,
    searchFilter,
    statusFilter,
    fromFilter,
    toFilter,
    totalConversations,
    conversations,
    nextConversationCursor,
    selectedKey,
    selectedConversation,
    listError,
    listReads,
    reset
  })

  function setSelection(group: LogConversationSummary | null) {
    selectedKey.value = group?.key ?? ''
    selectedConversation.value = group
    requests.value = []
    nextRequestCursor.value = ''
    anchored.value = false
  }

  const loadRounds = createConversationRoundsLoader({
    selectedKey,
    conversations,
    requests,
    nextRequestCursor,
    anchored,
    roundsError,
    roundsReads,
    bumpSelection: () => {
      selectionRevision++
    },
    setSelection,
    clearConversationDetails
  })

  async function chooseConversation(group: LogConversationSummary) {
    if (selectedKey.value === group.key) return
    roundsReads.invalidate(false)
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
    storageState.compactionError.value = ''
    lifetime++
    selectionRevision++
    listReads.invalidate()
    roundsReads.invalidate()
    clearDetailCache()
    detailErrors.value = {}
    conversations.value = []
    setSelection(null)
    nextConversationCursor.value = ''
    totalConversations.value = null
    listError.value = ''
    roundsError.value = ''
  }

  return {
    typeFilter,
    searchFilter,
    statusFilter,
    fromFilter,
    toFilter,
    totalConversations,
    conversations,
    nextConversationCursor,
    selectedKey,
    selectedConversation,
    requests,
    nextRequestCursor,
    anchored,
    listLoading,
    roundsLoading,
    listError,
    roundsError,
    details,
    detailErrors,
    active,
    ...storageState,
    loadDetail,
    loadConversations,
    loadRounds,
    selectConversation,
    locateRequest,
    refresh,
    reset
  }
}

export const useLogsStore = defineStore('logs', createLogsState)
