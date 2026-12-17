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

    <UiAlert v-if="error" type="error" closable @click:close="error = ''">
      {{ error }}
    </UiAlert>

    <BlockedLogsTable
      :groups="groups"
      :loading="loading"
      :expanded-groups="expandedGroups"
      :displayed-entries="displayedEntries"
      :group-details="groupDetails"
      :conversation-decisions="conversationDecisions"
      :updating-decision="updatingDecision"
      @toggle-group="toggleGroup"
      @load-more="loadMoreEntries"
      @open-detail="openDetail"
      @reveal-secret="openSecret"
      @open-delete="openDelete"
      @apply-decision="applyGateDecision"
      @remove-decision="removeGateDecision"
    >
      <template #footer>
        <footer class="pagination-bar">
          <div class="text-xs tabular-nums text-muted-foreground">
            {{ totalGroups }} 个会话 · 共 {{ total }} 条记录 · 第 {{ page }} / {{ pageCount }} 页
          </div>
          <div class="pagination-bar__controls">
            <UiSelect v-model="pageSize" :items="pageSizeItems" label="每页会话数" class="page-size-select" />
            <UiPagination v-model="page" :length="pageCount" aria-label="拦截记录会话分页" />
          </div>
        </footer>
      </template>
    </BlockedLogsTable>

    <BlockedLogDetailDialog v-model="detailDialog" :selected-log="selectedLog" :loading="detailLoading" />
    <AppDialog v-model="secretDialog" :title="secretDialogTitle" size="md">
      <UiProgress v-if="secretLoading" indeterminate color="primary" />
      <UiAlert v-else-if="secretError" type="error">{{ secretError }}</UiAlert>
      <BlockedLogSecretList v-else-if="secretItems.length" :items="secretItems" :truncated="secretTruncated" />
      <p v-if="!secretLoading && !secretError && !secretItems.length" class="text-sm text-muted-foreground">
        这条记录没有可查看的原文。
      </p>
      <template #actions>
        <UiButton variant="text" @click="secretDialog = false">关闭</UiButton>
      </template>
    </AppDialog>

    <ConfirmDialog
      v-model="deleteDialog"
      title="删除拦截记录"
      :message="
        deletingLog && deletingLog.hitCount > 1
          ? `确定删除这条记录及其累计的 ${deletingLog.hitCount} 次命中吗？${deletionScope}`
          : `确定删除这条拦截记录吗？${deletionScope}`
      "
      confirm-text="删除"
      :loading="deleting"
      @confirm="confirmDelete"
    />

    <ConfirmDialog
      v-model="clearDialog"
      title="清空拦截记录"
      :message="`确定清空全部 ${total} 条拦截记录吗？此操作无法撤销。${deletionScope}`"
      confirm-text="清空全部"
      :loading="deleting"
      @confirm="confirmClear"
    />
  </div>
</template>

<script setup lang="ts">
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { runWithBusy } from '@/shared/composables/runWithBusy'
import UiButton from '@/shared/ui/button/Button.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import BlockedLogsFilters from '@/features/observability/components/blocked-logs/BlockedLogsFilters.vue'
import BlockedLogsTable from '@/features/observability/components/blocked-logs/BlockedLogsTable.vue'
import BlockedLogDetailDialog from '@/features/observability/components/blocked-logs/BlockedLogDetailDialog.vue'
import BlockedLogSecretList from '@/features/observability/components/blocked-logs/BlockedLogSecretList.vue'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import {
  commandDecisionKey,
  parseBlockedLogSnippet,
  revealSecretFieldLabel,
  type BlockedLogGroupDetailState,
  type DisplayedBlockedLogEntry
} from '@/features/observability/utils/blockedLogPresentation'
import type { BlockedLogEntry, BlockedLogGroup, BlockedLogSecret, BlockedLogType, ContentSafetyAPIType } from '@/types'
import { observabilityApi } from '@/api/observability'
import { securityGateApi } from '@/api/security'
import { useAuthStore } from '@/shared/stores/auth'

const auth = useAuthStore()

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

const groupDetails = reactive(new Map<string, BlockedLogGroupDetailState>())

const displayedEntries = computed(() => {
  const result = new Map<string, DisplayedBlockedLogEntry[]>()
  for (const [key, detail] of groupDetails) {
    result.set(
      key,
      detail.logs.map(entry => ({ entry, snippet: parseBlockedLogSnippet(entry.promptSnippet) }))
    )
  }
  return result
})

const loading = ref(false)
const deleting = ref(false)
const error = ref('')
const detailDialog = ref(false)
const detailLoading = ref(false)
const selectedLog = ref<BlockedLogEntry | null>(null)
const deleteDialog = ref(false)
const deletingLog = ref<BlockedLogEntry | null>(null)
const clearDialog = ref(false)
const listReads = useLatestLoad(loading)
const detailReads = useLatestLoad(detailLoading)
watch(
  detailDialog,
  open => {
    if (!open) detailReads.invalidate()
  },
  { flush: 'sync' }
)

const pageCount = computed(() => Math.max(1, Math.ceil(totalGroups.value / pageSize.value)))
const hasFilters = computed(() =>
  Boolean(apiType.value || blockType.value || category.value || activeOnly.value || fromTime.value || toTime.value)
)

const asRFC3339 = (value: string) => (value ? new Date(value).toISOString() : '')

const loadLogs = async () => {
  error.value = ''
  return listReads.run(
    signal =>
      observabilityApi.getBlockedLogs(
        {
          apiType: apiType.value,
          blockType: blockType.value,
          category: category.value,
          activeOnly: activeOnly.value,
          from: asRFC3339(fromTime.value),
          to: asRFC3339(toTime.value),
          page: page.value,
          pageSize: pageSize.value,
          groupBy: 'conversation'
        },
        signal
      ),
    response => {
      groups.value = response.groups || []
      total.value = response.total || 0
      totalGroups.value = response.totalGroups || 0
      const visibleKeys = new Set(groups.value.map(group => group.key))
      expandedGroups.value = new Set([...expandedGroups.value].filter(key => visibleKeys.has(key)))
      groupDetails.clear()
      for (const key of expandedGroups.value) void loadEntriesPage(key)
      if (page.value > pageCount.value) {
        page.value = pageCount.value
      }
    },
    cause => {
      error.value = cause instanceof Error ? cause.message : '加载拦截记录失败'
      groups.value = []
      total.value = 0
      totalGroups.value = 0
    }
  )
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

const secretDialog = ref(false)
const secretLoading = ref(false)
const secretError = ref('')
const deletionScope = '仅删除拦截记录，放行规则、共享的加密原文和会话脱敏映射将保留。'
const secretTruncated = ref(false)
const secretItems = ref<BlockedLogSecret[]>([])
const secretDialogTitle = ref('')
const secretReads = useLatestLoad(secretLoading)
watch(
  secretDialog,
  open => {
    if (!open) {
      secretReads.invalidate()
      secretItems.value = []
      secretDialogTitle.value = ''
      secretError.value = ''
    }
  },
  { flush: 'sync' }
)
watch(
  () => auth.generation,
  () => {
    secretReads.invalidate()
    detailReads.invalidate()
    listReads.invalidate()
    secretDialog.value = false
    secretItems.value = []
    secretDialogTitle.value = ''
    secretError.value = ''
    detailDialog.value = false
    selectedLog.value = null
  },
  { flush: 'sync' }
)

const openSecret = (entry: BlockedLogEntry) => {
  secretDialogTitle.value = revealSecretFieldLabel(entry.actualAction)
  secretTruncated.value = !!entry.maskRefTruncated
  secretDialog.value = true
  secretItems.value = []
  secretError.value = ''
  return secretReads.run(
    signal => observabilityApi.revealBlockedLogSecrets(entry.id, signal),
    response => {
      secretTruncated.value = response.maskRefTruncated ?? !!entry.maskRefTruncated
      secretItems.value = response.secrets || []
      if (!secretItems.value.length) secretError.value = '这条记录没有可查看的原文'
    },
    cause => {
      secretError.value = cause instanceof Error ? cause.message : '查看原文失败'
    }
  )
}

const openDetail = async (id: number) => {
  detailDialog.value = true
  selectedLog.value = null
  return detailReads.run(
    signal => observabilityApi.getBlockedLog(id, signal),
    detail => {
      selectedLog.value = detail
    },
    cause => {
      detailDialog.value = false
      error.value = cause instanceof Error ? cause.message : '加载拦截详情失败'
    }
  )
}

const openDelete = (entry: BlockedLogEntry) => {
  deletingLog.value = entry
  deleteDialog.value = true
}

const confirmDelete = async () => {
  const target = deletingLog.value
  if (!target) return
  error.value = ''
  return runWithBusy(
    deleting,
    async () => {
      await observabilityApi.deleteBlockedLog(target.id)
      listReads.invalidate(false)
      detailReads.invalidate(false)
      detailDialog.value = false
      deleteDialog.value = false
      deletingLog.value = null
      await loadLogs()
    },
    err => {
      error.value = err instanceof Error ? err.message : '删除拦截记录失败'
    }
  )
}

const confirmClear = async () => {
  error.value = ''
  return runWithBusy(
    deleting,
    async () => {
      await observabilityApi.clearBlockedLogs()
      listReads.invalidate(false)
      detailReads.invalidate(false)
      detailDialog.value = false
      clearDialog.value = false
      if (page.value === 1) await loadLogs()
      else page.value = 1
    },
    err => {
      error.value = err instanceof Error ? err.message : '清空拦截记录失败'
    }
  )
}

const isExpanded = (key: string) => expandedGroups.value.has(key)

const loadEntriesPage = async (key: string) => {
  if (!isExpanded(key)) return
  if (!groupDetails.has(key)) {
    groupDetails.set(key, { logs: [], loading: false, error: '', total: 0 })
  }
  const detail = groupDetails.get(key)!
  if (detail.loading) return
  detail.loading = true
  detail.error = ''
  const nextPage = Math.floor(detail.logs.length / entryPageSize) + 1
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
    if (!response.logs) throw new Error('会话明细缺失，请刷新重试')
    const loaded = new Set(detail.logs.map(entry => entry.id))
    if (response.logs.some(entry => loaded.has(entry.id)) || (!response.logs.length && nextPage > 1)) {
      throw new Error('会话记录已变化，请刷新列表')
    }
    detail.logs.push(...response.logs)
    detail.total = response.total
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
      shouldLoad = true
    }
  }
  expandedGroups.value = next
  if (shouldLoad) void loadEntriesPage(key)
}

const loadMoreEntries = (key: string) => {
  void loadEntriesPage(key)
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
  const { conversationId, commandHash } = entry
  if (updatingDecision.value || !conversationId || !commandHash) return
  error.value = ''
  return runWithBusy(
    updatingDecision,
    async () => {
      await securityGateApi.addGateDecision({
        conversationId,
        decision,
        rule: entry.ruleName,
        command: entry.command,
        commandHash
      })
      await loadDecisions()
    },
    err => {
      error.value = err instanceof Error ? err.message : '写入会话名单失败'
    }
  )
}

const removeGateDecision = async (entry: BlockedLogEntry) => {
  const { conversationId, commandHash } = entry
  if (updatingDecision.value || !conversationId || !commandHash) return
  error.value = ''
  return runWithBusy(
    updatingDecision,
    async () => {
      await securityGateApi.removeGateDecisions(conversationId, commandHash)
      await loadDecisions()
    },
    err => {
      error.value = err instanceof Error ? err.message : '解除会话名单失败'
    }
  )
}

const { schedule: scheduleApplyFilters } = useDebouncedAction(applyFilters, 160)

watch([apiType, blockType, category, activeOnly, fromTime, toTime], scheduleApplyFilters)
watch(page, loadLogs)
watch(pageSize, () => {
  if (page.value === 1) loadLogs()
  else page.value = 1
})

function refreshDecisions() {
  void loadLogs()
  void loadDecisions()
}
onUnmounted(() => window.removeEventListener('gate-decided', refreshDecisions))
onMounted(() => {
  window.addEventListener('gate-decided', refreshDecisions)
  void loadLogs()
  void loadDecisions()
})
</script>

<style scoped src="@/features/observability/styles/blocked-logs.css"></style>
