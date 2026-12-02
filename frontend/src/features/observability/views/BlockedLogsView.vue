<template>
  <div class="blocked-logs-view">
    <PageHeader title="拦截记录" description="查看内容安全命中、危险命令与审批结果，可按入口、规则和时间筛选。">
        <UiBadge size="small" variant="tonal">{{ total }}</UiBadge>
        <UiButton variant="tonal" prepend-icon="mdi-refresh" :loading="loading" @click="loadLogs">刷新</UiButton>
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

    <section class="filters" aria-label="拦截记录筛选">
      <UiSelect v-model="apiType" :items="apiTypeItems" label="API 类型" density="compact" hide-details />
      <UiSelect v-model="blockType" :items="blockTypeItems" label="拦截类型" density="compact" hide-details />
      <UiSelect
        v-model="category"
        :items="categoryItems"
        label="类别"
        density="compact"
        hide-details
        :disabled="Boolean(blockType)"
      />
      <UiSwitch
        v-model="activeOnly"
        label="仅活跃会话"
        density="compact"
        hide-details
        color="primary"
        class="filter-switch"
      />
      <UiInput v-model="fromTime" type="datetime-local" label="开始时间" density="compact" hide-details />
      <UiInput v-model="toTime" type="datetime-local" label="结束时间" density="compact" hide-details />
      <UiButton color="primary" prepend-icon="mdi-magnify" class="filter-action" @click="applyFilters">应用</UiButton>
      <UiButton variant="text" class="filter-action" :disabled="!hasFilters" @click="resetFilters">重置</UiButton>
    </section>

    <UiAlert v-if="error" type="error" variant="tonal" density="compact" closable @click:close="error = ''">
      {{ error }}
    </UiAlert>

    <div class="table-frame">
      <UiTable density="compact" class="blocked-logs-table">
        <thead>
          <tr>
            <th class="expand-column"><span class="sr-only">展开状态</span></th>
            <th>时间</th>
            <th>会话 / 请求</th>
            <th>入口</th>
            <th>类型 / 规则</th>
            <th>模型 / 渠道</th>
            <th>命中片段</th>
            <th class="action-column">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td colspan="8" class="text-center text-muted-foreground py-10">
              <UiSpinner indeterminate size="24" width="2" color="primary" />
            </td>
          </tr>
          <tr v-else-if="groups.length === 0">
            <td colspan="8">
              <EmptyState variant="table" icon="mdi-filter-remove-outline" title="暂无拦截记录" description="调整筛选条件，或等待新的内容安全命中产生记录。" />
            </td>
          </tr>
          <template v-else>
            <template v-for="group in groups" :key="group.key">
              <tr
                class="group-row"
                tabindex="0"
                role="button"
                :aria-expanded="isExpanded(group.key)"
                :aria-label="groupAriaLabel(group)"
                @click="toggleGroup(group.key)"
                @keydown.enter.prevent="toggleGroup(group.key)"
                @keydown.space.prevent="toggleGroup(group.key)"
              >
                <td class="expand-cell">
                  <UiIcon size="20" :icon="isExpanded(group.key) ? 'mdi-chevron-down' : 'mdi-chevron-right'" />
                </td>
                <td class="time-cell">{{ formatTime(group.latestTimestamp) }}</td>
                <td class="identity-cell" :title="group.conversationId || group.latestLog?.requestId || ''">
                  <div class="font-medium">{{ groupIdentityLabel(group) }}</div>
                  <div class="text-xs text-muted-foreground">
                    {{
                      group.conversationId
                        ? `${group.count} 条记录`
                        : group.latestLog?.requestId || '旧记录无请求 ID'
                    }}
                  </div>
                </td>
                <td>
                  <div class="chip-list">
                    <UiBadge
                      v-for="value in group.apiTypes || []"
                      :key="value"
                      size="x-small"
                      :color="apiTypeColor(value)"
                      variant="tonal"
                    >
                      {{ apiTypeLabel(value) }}
                    </UiBadge>
                  </div>
                </td>
                <td class="type-cell">
                  <div class="chip-list">
                    <UiBadge
                      v-for="value in group.blockTypes || []"
                      :key="value"
                      size="x-small"
                      :color="blockTypeColor(value)"
                      variant="tonal"
                    >
                      {{ blockTypeLabel(value) }}
                    </UiBadge>
                  </div>
                </td>
                <td class="metadata-cell">
                  <div class="font-medium">{{ group.latestLog?.model || '--' }}</div>
                  <div class="text-xs text-muted-foreground">{{ group.latestLog?.channelName || '--' }}</div>
                </td>
                <td class="snippet-cell" :title="group.latestLog?.promptSnippet || ''">
                  {{ snippetPreview(group.latestLog?.promptSnippet) || '--' }}
                </td>
                <td class="action-cell text-muted-foreground">
                  {{ isExpanded(group.key) ? '收起' : '展开' }}
                </td>
              </tr>
              <tr
                v-if="isExpanded(group.key) && (groupDetail(group.key)?.loading || groupDetail(group.key)?.error)"
                class="detail-row detail-state-row"
              >
                <td class="detail-marker"><span aria-hidden="true"></span></td>
                <td colspan="7" class="detail-state-cell">
                  <UiSpinner v-if="groupDetail(group.key)?.loading" indeterminate size="18" width="2" />
                  <UiAlert
                    v-else-if="groupDetail(group.key)?.error"
                    type="error"
                    variant="text"
                    density="compact"
                    class="mb-0"
                  >
                    {{ groupDetail(group.key)?.error }}
                  </UiAlert>
                </td>
              </tr>
              <template v-if="isExpanded(group.key) && groupDetail(group.key)">
                <tr
                  v-for="{ entry, repeatKey, repeatCount, repeated } in displayedEntries.get(group.key) || []"
                  :key="`${group.key}:${entry.id}`"
                  class="detail-row"
                  :class="{ 'repeat-row': repeated }"
                >
                  <td class="detail-marker">
                    <UiButton
                      v-if="repeatCount > 1"
                      :icon="expandedRepeats.has(repeatKey) ? 'mdi-chevron-down' : 'mdi-chevron-right'"
                      variant="text"
                      size="small"
                      :aria-expanded="expandedRepeats.has(repeatKey)"
                      :aria-label="`展开或收起已加载的 ${repeatCount} 条相同脱敏片段`"
                      @click.stop="toggleRepeat(repeatKey)"
                    />
                    <span v-else aria-hidden="true"></span>
                  </td>
                  <td class="time-cell">{{ formatTime(entry.timestamp) }}</td>
                  <td class="request-id-cell" :title="entry.requestId || ''">
                    <div>{{ entry.requestId || '--' }}</div>
                    <div class="text-xs text-muted-foreground">
                      {{ repeatCount > 1 ? `相同片段 · 已加载 ${repeatCount} 条` : '请求 ID' }}
                    </div>
                  </td>
                  <td>
                    <UiBadge size="x-small" :color="apiTypeColor(entry.apiType)" variant="tonal">
                      {{ apiTypeLabel(entry.apiType) }}
                    </UiBadge>
                  </td>
                  <td class="type-cell">
                    <UiBadge size="x-small" :color="blockTypeColor(entry.blockType)" variant="tonal">
                      {{ blockTypeLabel(entry.blockType) }}
                    </UiBadge>
                    <UiBadge
                      v-if="parseBlockedLogSnippet(entry.promptSnippet).mode === 'mask'"
                      size="x-small"
                      color="info"
                      variant="tonal"
                      class="ml-1"
                    >已脱敏</UiBadge>
                    <div class="text-xs text-muted-foreground mt-1">{{ ruleLabel(entry.ruleName) }}</div>
                  </td>
                  <td class="metadata-cell">
                    <div class="font-medium">{{ entry.model || '--' }}</div>
                    <div class="text-xs text-muted-foreground">{{ entry.channelName || '--' }}</div>
                  </td>
                  <td class="snippet-cell" :title="entry.command || entry.promptSnippet || ''">
                    <span v-if="isDangerousCmdType(entry.blockType) && entry.command" class="command-text">
                      {{ entry.command }}
                    </span>
                    <template v-else>{{ snippetPreview(entry.promptSnippet) || '--' }}</template>
                  </td>
                  <td class="action-cell">
                    <UiBadge
                      v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && conversationDecision(entry)"
                      size="x-small"
                      :color="conversationDecision(entry) === 'allow' ? 'success' : 'error'"
                      variant="tonal"
                      class="decision-chip"
                    >
                      {{ conversationDecision(entry) === 'allow' ? '已加白' : '已加黑' }}
                    </UiBadge>
                    <UiTooltip v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && entry.commandHash" text="放行本会话的同命令及执行上下文">
                      <template #activator="{ props }">
                        <UiButton
                          v-bind="props"
                          icon="mdi-check-circle-outline"
                          color="success"
                          variant="text"
                          size="small"
                          class="table-action"
                          :aria-label="`移入白名单 ${entry.id}`"
                          :disabled="updatingDecision"
                          @click.stop="applyGateDecision(entry, 'allow')"
                        />
                      </template>
                    </UiTooltip>
                    <UiTooltip v-if="isDangerousCmdType(entry.blockType) && entry.conversationId && entry.commandHash" text="拦截本会话的同命令及执行上下文">
                      <template #activator="{ props }">
                        <UiButton
                          v-bind="props"
                          icon="mdi-block-helper"
                          color="error"
                          variant="text"
                          size="small"
                          class="table-action"
                          :aria-label="`移入黑名单 ${entry.id}`"
                          :disabled="updatingDecision"
                          @click.stop="applyGateDecision(entry, 'block')"
                        />
                      </template>
                    </UiTooltip>
                    <UiTooltip
                      v-if="entry.conversationId && conversationDecision(entry)"
                      text="解除名单（恢复 AI 审查）"
                    >
                      <template #activator="{ props }">
                        <UiButton
                          v-bind="props"
                          icon="mdi-playlist-remove"
                          variant="text"
                          size="small"
                          class="table-action"
                          :aria-label="`解除名单 ${entry.id}`"
                          :disabled="updatingDecision"
                          @click.stop="removeGateDecision(entry)"
                        />
                      </template>
                    </UiTooltip>
                    <UiTooltip text="查看详情">
                      <template #activator="{ props }">
                        <UiButton
                          v-bind="props"
                          icon="mdi-open-in-new"
                          variant="text"
                          size="small"
                          class="table-action"
                          :aria-label="`查看记录 ${entry.id}`"
                          @click.stop="openDetail(entry.id)"
                        />
                      </template>
                    </UiTooltip>
                    <UiTooltip text="删除记录">
                      <template #activator="{ props }">
                        <UiButton
                          v-bind="props"
                          icon="mdi-delete"
                          color="error"
                          variant="text"
                          size="small"
                          class="table-action"
                          :aria-label="`删除记录 ${entry.id}`"
                          @click.stop="openDelete(entry)"
                        />
                      </template>
                    </UiTooltip>
                  </td>
                </tr>
                <tr v-if="hasMoreEntries(group.key)" class="detail-row detail-more-row">
                  <td class="detail-marker"><span aria-hidden="true"></span></td>
                  <td colspan="7" class="detail-more-cell">
                    <UiButton
                      variant="tonal"
                      size="small"
                      :loading="groupDetail(group.key)?.loading"
                      @click.stop="loadMoreEntries(group.key)"
                    >
                      加载更多（{{ loadedCount(group.key) }} / {{ group.count }}）
                    </UiButton>
                  </td>
                </tr>
              </template>
            </template>
          </template>
        </tbody>
      </UiTable>
    </div>

    <footer class="pagination-bar">
      <div class="text-sm text-muted-foreground">{{ totalGroups }} 个会话 · {{ total }} 条记录</div>
      <UiPagination
        v-model="page"
        :length="pageCount"
        :total-visible="5"
        density="comfortable"
        aria-label="拦截记录会话分页"
      />
      <UiSelect
        v-model="pageSize"
        :items="pageSizeItems"
        label="每页"
        density="compact"
        hide-details
        class="page-size-select"
      />
    </footer>

    <AppDialog v-model="detailDialog" title="拦截详情" size="lg">
      <UiBadge v-if="selectedLog" size="small" :color="blockTypeColor(selectedLog.blockType)" variant="tonal" class="mb-3">
        {{ blockTypeLabel(selectedLog.blockType) }}
      </UiBadge>
      <UiProgress v-if="detailLoading" indeterminate color="primary" />
      <dl v-else-if="selectedLog" class="detail-grid">
        <dt>时间</dt>
        <dd>{{ formatTime(selectedLog.timestamp) }}</dd>
        <dt>API 类型</dt>
        <dd>{{ apiTypeLabel(selectedLog.apiType) }}</dd>
        <dt>规则</dt>
        <dd>{{ ruleLabel(selectedLog.ruleName) }}</dd>
        <dt>模型</dt>
        <dd>{{ selectedLog.model || '--' }}</dd>
        <dt>渠道</dt>
        <dd>{{ selectedLog.channelName || '--' }}</dd>
        <dt>会话 ID</dt>
        <dd class="break-text">{{ selectedLog.conversationId || '--' }}</dd>
        <dt>请求 ID</dt>
        <dd class="break-text">{{ selectedLog.requestId || '--' }}</dd>
        <template v-if="selectedLog.aiReview">
          <dt>AI 复核模型</dt>
          <dd>{{ selectedLog.aiReview.model || '--' }}</dd>
          <dt>AI 复核渠道</dt>
          <dd>{{ selectedLog.aiReview.channelName || '--' }}</dd>
          <dt>AI 复核原因</dt>
          <dd class="break-text">{{ selectedLog.aiReview.reason }}</dd>
          <dt>AI 复核来源</dt>
          <dd>{{ selectedLog.aiReview.reused ? '复用同会话结论' : '本次复核' }}</dd>
          <dt>AI 复核日志</dt>
          <dd>
            <UiButton
              v-if="selectedLog.aiReview.requestId"
              size="small"
              variant="tonal"
              :to="{ path: '/logs', query: { tab: 'system', id: selectedLog.aiReview.requestId } }"
            >查看复核请求与响应</UiButton>
          </dd>
        </template>
        <template v-if="isDangerousCmdType(selectedLog.blockType)">
          <dt>命中的命令</dt>
          <dd>
            <pre class="snippet-detail">{{ selectedLog.command || snippetPreview(selectedLog.promptSnippet) || '--' }}</pre>
          </dd>
        </template>
        <dt>命中片段</dt>
        <dd>
          <JsonPreviewTrigger :data="selectedLog.promptSnippet || ''" title="拦截记录内容"><pre class="snippet-detail">{{ selectedLog.promptSnippet || '--' }}</pre></JsonPreviewTrigger>
        </dd>
      </dl>
      <template #actions>
        <UiButton variant="text" @click="detailDialog = false">关闭</UiButton>
      </template>
    </AppDialog>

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
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import { formatDateTime } from '@/shared/utils/datetime'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import {
  blockedLogSnippetPreview as snippetPreview,
  groupRepeatedBlockedLogs,
  parseBlockedLogSnippet
} from '@/features/observability/utils/blockedLogPresentation'
import {
  api,
  type BlockedLogEntry,
  type BlockedLogGroup,
  type BlockedLogType,
  type ContentSafetyAPIType
} from '@/api'

const apiTypeItems: Array<{ title: string; value: ContentSafetyAPIType | '' }> = [
  { title: '全部入口', value: '' },
  { title: 'Messages', value: 'messages' },
  { title: 'Responses', value: 'responses' },
  { title: 'Chat', value: 'chat' },
  { title: 'Gemini', value: 'gemini' }
]

const blockTypeItems: Array<{ title: string; value: BlockedLogType | '' }> = [
  { title: '全部类型', value: '' },
  { title: '敏感词', value: 'sensitive_word' },
  { title: '个人信息', value: 'sensitive_info' },
  { title: '凭据', value: 'credential' },
  { title: '危险命令', value: 'dangerous_cmd' },
  { title: '危险命令（AI 闸门拦截）', value: 'dangerous_cmd_ai' },
  { title: '危险命令（AI 闸门放行）', value: 'dangerous_cmd_allow' },
  { title: '工具语义观察（历史）', value: 'semantic_observe' },
  { title: '白名单放行', value: 'whitelist' },
  { title: '放行字面量', value: 'allowlist' },
  { title: '自定义规则脱敏', value: 'custom_rule' },
  { title: '还原未命中', value: 'restore_miss' }
]

const pageSizeItems = [20, 50, 100]
const entryPageSize = 50
const apiType = ref<ContentSafetyAPIType | ''>('')
const blockType = ref<BlockedLogType | ''>('')
const category = ref<'dangerous_cmd' | ''>('')
const activeOnly = ref(false)
const fromTime = ref('')
const toTime = ref('')

const categoryItems: Array<{ title: string; value: 'dangerous_cmd' | '' }> = [
  { title: '全部类别', value: '' },
  { title: '危险命令相关', value: 'dangerous_cmd' }
]
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)
const totalGroups = ref(0)
const groups = ref<BlockedLogGroup[]>([])
const expandedGroups = ref<Set<string>>(new Set())
const expandedRepeats = ref<Set<string>>(new Set())

interface GroupDetailState {
  logs: BlockedLogEntry[]
  loading: boolean
  error: string
  loadedAll: boolean
}

const groupDetails = reactive(new Map<string, GroupDetailState>())

interface DisplayedLogEntry {
  entry: BlockedLogEntry
  repeatKey: string
  repeatCount: number
  repeated: boolean
}

// 仅折叠已加载的相同审计片段；原始分页游标与逐条操作仍使用完整记录。
const displayedEntries = computed(() => {
  const result = new Map<string, DisplayedLogEntry[]>()
  for (const [key, detail] of groupDetails) {
    const rows: DisplayedLogEntry[] = []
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
onUnmounted(() => { disposed = true; listRevision++; detailRevision++ })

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
    const response = await api.getBlockedLogs({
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
    const detail = await api.getBlockedLog(id)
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
    await api.deleteBlockedLog(deletingLog.value.id)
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
    await api.clearBlockedLogs()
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

const apiTypeLabel = (value: ContentSafetyAPIType) =>
  ({
    messages: 'Messages',
    responses: 'Responses',
    chat: 'Chat',
    gemini: 'Gemini'
  })[value]

const apiTypeColor = (value: ContentSafetyAPIType) =>
  ({
    messages: 'primary',
    responses: 'secondary',
    chat: 'info',
    gemini: 'success'
  })[value]

const blockTypeLabel = (value: BlockedLogType) =>
  ({
    sensitive_word: '敏感词',
    sensitive_info: '个人信息',
    credential: '凭据',
    dangerous_cmd: '危险命令',
    whitelist: '白名单放行',
    dangerous_cmd_ai: '危险命令·AI 拦截',
    dangerous_cmd_allow: '危险命令·AI 放行',
    semantic_observe: '工具语义观察（历史）',
    allowlist: '放行字面量',
    custom_rule: '自定义规则脱敏',
    restore_miss: '还原未命中'
  })[value]

const blockTypeColor = (value: BlockedLogType) =>
  ({
    sensitive_word: 'error',
    sensitive_info: 'warning',
    credential: 'error',
    dangerous_cmd: 'error',
    whitelist: 'success',
    dangerous_cmd_ai: 'error',
    dangerous_cmd_allow: 'success',
    semantic_observe: 'info',
    allowlist: 'success',
    custom_rule: 'warning',
    restore_miss: 'warning'
  })[value]

const ruleLabels: Record<string, string> = {
  pornography: '色情',
  gambling: '赌博',
  drugs: '毒品',
  violence_terror: '暴力与恐怖',
  political: '政治敏感',
  illegal_crime: '违法犯罪',
  custom: '自定义敏感词',
  api_key: 'API Key',
  named_secret: '密码与命名密钥',
  private_key: 'PEM 私钥',
  connection_string: '数据库连接串',
  high_entropy: '高熵环境变量值',
  phone: '手机号',
  id_card: '身份证号',
  email: '邮箱',
  ip_address: 'IP 地址',
  destructive: '破坏性命令',
  download_execute: '远程下载执行',
  reverse_shell: '反弹 Shell',
  privilege_escalation: '权限提升',
  environment_tampering: '环境变量篡改'
}

const ruleLabel = (value?: string) => (value ? ruleLabels[value] || value : '--')

const groupIdentityLabel = (group: BlockedLogGroup) => {
  if (group.conversationId) return group.conversationId
  if (group.latestLog?.requestId) return '旧记录（按请求保留）'
  return '旧记录（未关联）'
}

const isExpanded = (key: string) => expandedGroups.value.has(key)

const groupDetail = (key: string) => groupDetails.get(key)

const loadedCount = (key: string) => groupDetails.get(key)?.logs.length || 0

const hasMoreEntries = (key: string) => {
  const detail = groupDetails.get(key)
  return Boolean(detail && !detail.loadedAll)
}

const loadEntriesPage = async (key: string, reset: boolean) => {
  if (!isExpanded(key) || !groupDetails.has(key)) return
  const detail = groupDetails.get(key)!
  if (detail.loading) return
  detail.loading = true
  detail.error = ''
  const nextPage = reset ? 1 : Math.floor(detail.logs.length / entryPageSize) + 1
  try {
    const response = await api.getBlockedLogGroupEntries({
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

const groupAriaLabel = (group: BlockedLogGroup) =>
  `${groupIdentityLabel(group)}，${group.count} 条记录，${isExpanded(group.key) ? '已展开' : '已折叠'}`

// 命令名单按会话与完整命令身份匹配，旧记录没有身份时不能据展示片段授权。

const conversationDecisions = ref<Map<string, 'allow' | 'block'>>(new Map())
const updatingDecision = ref(false)

const isDangerousCmdType = (value: BlockedLogType) =>
  value === 'dangerous_cmd' || value === 'dangerous_cmd_ai' || value === 'dangerous_cmd_allow'

const commandDecisionKey = (conversationId: string, commandHash: string) => `${conversationId}\0${commandHash}`

const conversationDecision = (entry: BlockedLogEntry): 'allow' | 'block' | undefined =>
  entry.conversationId && entry.commandHash
    ? conversationDecisions.value.get(commandDecisionKey(entry.conversationId, entry.commandHash))
    : undefined

const loadDecisions = async () => {
  try {
    const response = await api.listGateDecisions()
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
    await api.addGateDecision({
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
    await api.removeGateDecisions(entry.conversationId, entry.commandHash)
    await loadDecisions()
  } catch (err) {
    error.value = err instanceof Error ? err.message : '解除会话名单失败'
  } finally {
    updatingDecision.value = false
  }
}

const formatTime = (value?: string) => {
  if (!value) return '--'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : formatDateTime(date)
}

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
