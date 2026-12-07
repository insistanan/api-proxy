<template>
  <div class="blocked-logs-view">
    <PageHeader title="拦截记录" description="查看内容安全命中、危险命令与审批结果，可按入口、规则和时间筛选。">
        <UiBadge size="small" variant="tonal">{{ total }}</UiBadge>
        <UiButton variant="outlined" prepend-icon="mdi-refresh" :loading="loading" @click="loadLogs">刷新</UiButton>
        <span class="mx-1 h-5 w-px bg-border/80" aria-hidden="true"></span>
        <UiButton
          color="error"
          variant="tonal"
          prepend-icon="mdi-delete"
          :disabled="total === 0"
          @click="clearDialog = true"
        >
          清空全部
        </UiButton>
    </PageHeader>

    <BlockedLogsFilters
      v-model:api-type="apiType"
      v-model:block-type="blockType"
      v-model:category="category"
      v-model:active-only="activeOnly"
      v-model:from-time="fromTime"
      v-model:to-time="toTime"
      :has-filters="hasFilters"
      @apply="applyFilters"
      @reset="resetFilters"
    />

    <UiAlert v-if="error" type="error" variant="tonal" density="compact" closable @click:close="error = ''">
      {{ error }}
    </UiAlert>

    <BlockedLogsTable
      :groups="groups"
      :loading="loading"
      :expanded-groups="expandedGroups"
      :expanded-repeats="expandedRepeats"
      :displayed-entries="displayedEntries"
      :group-details="groupDetails"
      :conversation-decisions="conversationDecisions"
      :updating-decision="updatingDecision"
      @toggle-group="toggleGroup"
      @toggle-repeat="toggleRepeat"
      @load-more="loadMoreEntries"
      @open-detail="openDetail"
      @open-delete="openDelete"
      @apply-decision="applyGateDecision"
      @remove-decision="removeGateDecision"
    >
      <template #footer>
        <footer class="pagination-bar">
          <div class="text-xs tabular-nums text-muted-foreground">
            {{ totalGroups }} 个会话 · 共 {{ total }} 条 · 第 {{ page }} / {{ pageCount }} 页
          </div>
          <div class="pagination-bar__controls">
            <UiSelect
              v-model="pageSize"
              :items="pageSizeItems"
              label="每页"
              density="compact"
              hide-details
              class="page-size-select"
            />
            <UiPagination
              v-model="page"
              :length="pageCount"
              :total-visible="5"
              density="compact"
              aria-label="拦截记录会话分页"
            />
          </div>
        </footer>
      </template>
    </BlockedLogsTable>

    <BlockedLogDetailDialog v-model="detailDialog" :selected-log="selectedLog" :loading="detailLoading" />

    <ConfirmDialog
      v-model="deleteDialog"
      title="删除拦截记录"
      message="确定删除这条拦截记录吗？"
      confirm-text="删除"
      :loading="deleting"
      @confirm="confirmDelete"
    />

    <ConfirmDialog
      v-model="clearDialog"
      title="清空拦截记录"
      :message="`确定清空全部 ${total} 条拦截记录吗？此操作无法撤销。`"
      confirm-text="清空全部"
      :loading="deleting"
      @confirm="confirmClear"
    />
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import BlockedLogsFilters from '@/features/observability/components/blocked-logs/BlockedLogsFilters.vue'
import BlockedLogsTable from '@/features/observability/components/blocked-logs/BlockedLogsTable.vue'
import BlockedLogDetailDialog from '@/features/observability/components/blocked-logs/BlockedLogDetailDialog.vue'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import {
  commandDecisionKey,
  groupRepeatedBlockedLogs,
  type BlockedLogGroupDetailState,
  type DisplayedBlockedLogEntry
} from '@/features/observability/utils/blockedLogPresentation'
import type { BlockedLogEntry, BlockedLogGroup, BlockedLogType, ContentSafetyAPIType } from '@/types'
import { observabilityApi } from '@/api/observability'
import { securityGateApi } from '@/api/security'

const pageSizeItems = [20, 50, 100]
const entryPageSize = 50
const apiType = ref<ContentSafetyAPIType | ''>('')
const blockType = ref<BlockedLogType | ''>('')
const category = ref<'dangerous_cmd' | ''>('')
const activeOnly = ref(false)
const fromTime = ref('')
const toTime = ref('')

const page = ref(1)
const pageSize = ref(20)
const total = ref(0)
const totalGroups = ref(0)
const groups = ref<BlockedLogGroup[]>([])
const expandedGroups = ref<Set<string>>(new Set())
const expandedRepeats = ref<Set<string>>(new Set())

const groupDetails = reactive(new Map<string, BlockedLogGroupDetailState>())

// 仅折叠已加载的相同审计片段；原始分页游标与逐条操作仍使用完整记录。
const displayedEntries = computed(() => {
  const result = new Map<string, DisplayedBlockedLogEntry[]>()
  for (const [key, detail] of groupDetails) {
    const rows: DisplayedBlockedLogEntry[] = []
    for (const group of groupRepeatedBlockedLogs(detail.logs)) {
      const entry = group.entry
      rows.push({ entry, repeatKey: group.key, repeatCount: group.entries.length, repeated: false })
      if (expandedRepeats.value.has(group.key)) {
        for (const duplicate of group.entries.slice(1)) {
          rows.push({ entry: duplicate, repeatKey: group.key, repeatCount: 0, repeated: true })
        }
      }
    }
    result.set(key, rows)
  }
  return result
})

const toggleRepeat = (key: string) => {
  const next = new Set(expandedRepeats.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedRepeats.value = next
}
const loading = ref(false)
const deleting = ref(false)
const error = ref('')
const detailDialog = ref(false)
const detailLoading = ref(false)
const selectedLog = ref<BlockedLogEntry | null>(null)
const deleteDialog = ref(false)
const deletingLog = ref<BlockedLogEntry | null>(null)
const clearDialog = ref(false)
let listRevision = 0
let detailRevision = 0
let disposed = false
watch(detailDialog, open => { if (!open) { detailRevision++; detailLoading.value = false } }, { flush: 'sync' })
let filterTimer: ReturnType<typeof setTimeout> | undefined
onUnmounted(() => {
  disposed = true
  listRevision++
  detailRevision++
  if (filterTimer !== undefined) clearTimeout(filterTimer)
})

const pageCount = computed(() => Math.max(1, Math.ceil(totalGroups.value / pageSize.value)))
const hasFilters = computed(() =>
  Boolean(apiType.value || blockType.value || category.value || activeOnly.value || fromTime.value || toTime.value)
)

const asRFC3339 = (value: string) => (value ? new Date(value).toISOString() : '')

const loadLogs = async () => {
  const revision = ++listRevision
  loading.value = true
  error.value = ''
  try {
    const response = await observabilityApi.getBlockedLogs({
      apiType: apiType.value,
      blockType: blockType.value,
      category: category.value,
      activeOnly: activeOnly.value,
      from: asRFC3339(fromTime.value),
      to: asRFC3339(toTime.value),
      page: page.value,
      pageSize: pageSize.value,
      groupBy: 'conversation'
    })
    if (disposed || revision !== listRevision) return
    groups.value = response.groups || []
    expandedRepeats.value = new Set()
    total.value = response.total || 0
    totalGroups.value = response.totalGroups || 0
    const visibleKeys = new Set(groups.value.map(group => group.key))
    expandedGroups.value = new Set([...expandedGroups.value].filter(key => visibleKeys.has(key)))
    for (const key of [...groupDetails.keys()]) {
      if (!visibleKeys.has(key)) groupDetails.delete(key)
    }
    // 筛选条件变化后组内明细可能不再命中，重置为待加载状态。
    if (expandedGroups.value.size > 0) {
      for (const key of expandedGroups.value) {
        groupDetails.set(key, { logs: [], loading: false, error: '', loadedAll: false })
        void loadEntriesPage(key, true)
      }
    }
    if (page.value > pageCount.value) {
      page.value = pageCount.value
    }
  } catch (err) {
    if (disposed || revision !== listRevision) return
    error.value = err instanceof Error ? err.message : '加载拦截记录失败'
    groups.value = []
    total.value = 0
    totalGroups.value = 0
  } finally {
    if (revision === listRevision) loading.value = false
  }
}

const applyFilters = () => {
  if (fromTime.value && toTime.value && new Date(fromTime.value) > new Date(toTime.value)) {
    error.value = '开始时间不能晚于结束时间'
    return
  }
  if (page.value === 1) loadLogs()
  else page.value = 1
}

const resetFilters = () => {
  apiType.value = ''
  blockType.value = ''
  category.value = ''
  activeOnly.value = false
  fromTime.value = ''
  toTime.value = ''
  applyFilters()
}

const openDetail = async (id: number) => {
  const revision = ++detailRevision
  detailDialog.value = true
  detailLoading.value = true
  selectedLog.value = null
  try {
    const detail = await observabilityApi.getBlockedLog(id)
    if (disposed || revision !== detailRevision) return
    selectedLog.value = detail
  } catch (err) {
    if (disposed || revision !== detailRevision) return
    detailDialog.value = false
    error.value = err instanceof Error ? err.message : '加载拦截详情失败'
  } finally {
    if (revision === detailRevision) detailLoading.value = false
  }
}

const openDelete = (entry: BlockedLogEntry) => {
  deletingLog.value = entry
  deleteDialog.value = true
}

const confirmDelete = async () => {
  if (!deletingLog.value) return
  deleting.value = true
  error.value = ''
  try {
    await observabilityApi.deleteBlockedLog(deletingLog.value.id)
    listRevision++
    detailRevision++
    detailDialog.value = false
    deleteDialog.value = false
    deletingLog.value = null
    await loadLogs()
  } catch (err) {
    error.value = err instanceof Error ? err.message : '删除拦截记录失败'
  } finally {
    deleting.value = false
  }
}

const confirmClear = async () => {
  deleting.value = true
  error.value = ''
  try {
    await observabilityApi.clearBlockedLogs()
    listRevision++
    detailRevision++
    detailDialog.value = false
    clearDialog.value = false
    if (page.value === 1) await loadLogs()
    else page.value = 1
  } catch (err) {
    error.value = err instanceof Error ? err.message : '清空拦截记录失败'
  } finally {
    deleting.value = false
  }
}

const isExpanded = (key: string) => expandedGroups.value.has(key)

const loadEntriesPage = async (key: string, reset: boolean) => {
  if (!isExpanded(key) || !groupDetails.has(key)) return
  const detail = groupDetails.get(key)!
  if (detail.loading) return
  detail.loading = true
  detail.error = ''
  const nextPage = reset ? 1 : Math.floor(detail.logs.length / entryPageSize) + 1
  try {
    const response = await observabilityApi.getBlockedLogGroupEntries({
      apiType: apiType.value,
      blockType: blockType.value,
      category: category.value,
      activeOnly: activeOnly.value,
      from: asRFC3339(fromTime.value),
      to: asRFC3339(toTime.value),
      page: nextPage,
      pageSize: entryPageSize,
      groupKey: key
    })
    if (reset) detail.logs = response.logs || []
    else detail.logs.push(...(response.logs || []))
    detail.loadedAll = detail.logs.length >= (response.total || 0)
  } catch (err) {
    detail.error = err instanceof Error ? err.message : '加载会话明细失败'
  } finally {
    detail.loading = false
  }
}

const toggleGroup = (key: string) => {
  const next = new Set(expandedGroups.value)
  let shouldLoad = false
  if (next.has(key)) {
    next.delete(key)
  } else {
    next.add(key)
    if (!groupDetails.has(key)) {
      groupDetails.set(key, { logs: [], loading: false, error: '', loadedAll: false })
      shouldLoad = true
    }
  }
  expandedGroups.value = next
  if (shouldLoad) void loadEntriesPage(key, true)
}

const loadMoreEntries = (key: string) => {
  void loadEntriesPage(key, false)
}

// 命令名单按会话与完整命令身份匹配，旧记录没有身份时不能据展示片段授权。

const conversationDecisions = ref<Map<string, 'allow' | 'block'>>(new Map())
const updatingDecision = ref(false)

const loadDecisions = async () => {
  try {
    const response = await securityGateApi.listGateDecisions()
    const map = new Map<string, 'allow' | 'block'>()
    for (const decision of response.decisions || []) {
      if (decision.commandHash) {
        map.set(commandDecisionKey(decision.conversationId, decision.commandHash), decision.decision)
      }
    }
    conversationDecisions.value = map
  } catch (err) {
    error.value = err instanceof Error ? err.message : '加载会话名单失败'
  }
}

const applyGateDecision = async (entry: BlockedLogEntry, decision: 'allow' | 'block') => {
  if (!entry.conversationId || !entry.commandHash) return
  updatingDecision.value = true
  error.value = ''
  try {
    await securityGateApi.addGateDecision({
      conversationId: entry.conversationId,
      decision,
      rule: entry.ruleName,
      command: entry.command,
      commandHash: entry.commandHash
    })
    await loadDecisions()
  } catch (err) {
    error.value = err instanceof Error ? err.message : '写入会话名单失败'
  } finally {
    updatingDecision.value = false
  }
}

const removeGateDecision = async (entry: BlockedLogEntry) => {
  if (!entry.conversationId || !entry.commandHash) return
  updatingDecision.value = true
  error.value = ''
  try {
    await securityGateApi.removeGateDecisions(entry.conversationId, entry.commandHash)
    await loadDecisions()
  } catch (err) {
    error.value = err instanceof Error ? err.message : '解除会话名单失败'
  } finally {
    updatingDecision.value = false
  }
}

const scheduleApplyFilters = () => {
  if (filterTimer !== undefined) clearTimeout(filterTimer)
  filterTimer = setTimeout(() => {
    filterTimer = undefined
    applyFilters()
  }, 160)
}

watch([apiType, blockType, category, activeOnly, fromTime, toTime], scheduleApplyFilters)
watch(page, loadLogs)
watch(pageSize, () => {
  if (page.value === 1) loadLogs()
  else page.value = 1
})

onMounted(() => {
  void loadLogs()
  void loadDecisions()
})
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
