<template>
  <div class="request-logs-view" :class="{ 'system-tab-active': activeTab === 'system' }">
    <div class="logs-page-header">
      <PageHeader title="请求与会话观测" description="查看上游尝试、会话轨迹，以及模型每次调用的上下文与变化。">
        <template v-if="activeTab === 'request'">
          <UiButton
            variant="outlined"
            size="small"
            prepend-icon="mdi-download"
            :disabled="!requestLogs.length"
            @click="exportCurrentPage"
            >导出本页</UiButton
          >
          <span class="mx-0.5 h-5 w-px bg-border/80" aria-hidden="true"></span>
          <UiButton color="error" variant="tonal" size="small" prepend-icon="mdi-broom" @click="openPurgeDialog"
            >清理日志</UiButton
          >
        </template>
      </PageHeader>
      <div class="logs-toolbar">
        <UiTabs v-model="activeTab" class="logs-tabs" aria-label="日志视图">
          <UiButton role="tab" variant="text" value="request">模型调用</UiButton>
          <UiButton role="tab" variant="text" value="stats">统计概览</UiButton>
          <UiButton role="tab" variant="text" value="system">会话轨迹</UiButton>
          <UiButton role="tab" variant="text" value="review">对话复盘</UiButton>
          <UiButton role="tab" variant="text" value="runtime">运行日志</UiButton>
        </UiTabs>
      </div>
      <LogStorageStatus class="logs-storage" />
    </div>

    <div v-show="activeTab === 'request'" class="request-tab-panel">
      <UiButton v-if="drilled" variant="text" size="small" class="self-start" @click="activeTab = 'stats'"
        >返回统计概览</UiButton
      >
      <div class="logs-actions mb-2.5">
        <UiInput
          v-model="searchText"
          aria-label="搜索请求日志"
          placeholder="搜索请求、会话、渠道、模型或错误"
          prepend-inner-icon="mdi-magnify"
          density="compact"
          hide-details
          clearable
          class="log-search-field"
          @keydown.enter.prevent="!$event.isComposing && resetAndLoad()"
        />
        <UiSelect v-model="datePreset" :items="datePresetItems" label="时间范围" class="date-preset-select" />
        <UiSelect v-model="dimensions.type" :items="typeItems" label="入口类型" class="type-filter-select" />
        <UiSelect v-model="dimensions.status" :items="logStatusItems" label="状态" class="type-filter-select" />
        <UiSelect v-model="sortField" :items="sortItems" label="排序字段" class="type-filter-select" />
        <UiButton
          variant="outlined"
          size="small"
          class="sort-order-button"
          @click="sortOrder = sortOrder === 'desc' ? 'asc' : 'desc'"
        >
          {{ sortOrder === 'desc' ? '降序' : '升序' }}
        </UiButton>
        <span class="logs-count text-xs text-muted-foreground" role="status"
          >共 {{ loading && !requestLogs.length ? '…' : totalLogs.toLocaleString() }} 次</span
        >
        <UiButton
          color="primary"
          variant="tonal"
          size="small"
          prepend-icon="mdi-refresh"
          :loading="loading"
          @click="loadLogs"
          >刷新</UiButton
        >
      </div>

      <details class="advanced-filters mb-2.5">
        <summary>
          更多筛选与自定义时间<span v-if="advancedSummary"> · {{ advancedSummary }}</span>
        </summary>
        <div class="advanced-filters__grid">
          <UiInput v-model="dimensions.channel" label="渠道名称（精确）" density="compact" hide-details clearable />
          <UiInput v-model="dimensions.model" label="映射目标（精确）" density="compact" hide-details clearable />
          <UiInput v-model="dimensions.errorType" label="错误类型" density="compact" hide-details clearable />
          <UiInput v-model="dimensions.upstream" label="上游地址" density="compact" hide-details clearable />
          <UiInput v-model="dimensions.keyMask" label="密钥掩码" density="compact" hide-details clearable />
          <UiSelect v-model="retriedFilter" :items="booleanFilterItems" label="是否重试" />
          <UiSelect v-model="streamFilter" :items="booleanFilterItems" label="是否流式" />
          <UiInput
            v-if="datePreset === 'custom'"
            v-model="fromTime"
            type="datetime-local"
            label="开始时间"
            density="compact"
            hide-details
          />
          <UiInput
            v-if="datePreset === 'custom'"
            v-model="toTime"
            type="datetime-local"
            label="结束时间"
            density="compact"
            hide-details
          />
          <UiButton variant="text" color="primary" prepend-icon="mdi-filter-remove-outline" @click="clearFilters"
            >清除全部筛选</UiButton
          >
        </div>
      </details>

      <UiAlert v-if="purgeNotice" type="success" class="mb-4" closable @click:close="purgeNotice = ''">
        {{ purgeNotice }}
      </UiAlert>
      <UiAlert v-if="logsStore.compactionError" type="warning" class="mb-4">
        日志已删除，空间回收未完成：{{ logsStore.compactionError }}
        <UiButton variant="text" :loading="purging" @click="logsStore.retryCompaction">仅重试压缩</UiButton>
      </UiAlert>

      <UiAlert v-if="error" type="error" class="mb-4">
        {{ error }}
        <span v-if="requestLogs.length">；下方保留上次成功加载的结果。</span>
      </UiAlert>

      <UiCard class="logs-table-card" :aria-busy="loading">
        <UiProgress :active="loading" :indeterminate="loading" color="primary" height="2" />
        <UiTable class="request-logs-table">
          <thead>
            <tr>
              <th>时间</th>
              <th>入口</th>
              <th>渠道</th>
              <th>状态</th>
              <th>模型转换</th>
              <th>首字/耗时</th>
              <th>Token I/O</th>
              <th>缓存</th>
              <th>输出速度</th>
              <th>终止/失败原因</th>
              <th class="action-column">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading && requestLogs.length === 0">
              <td colspan="11" class="text-center text-muted-foreground py-8">
                <UiSpinner size="24" width="2" color="primary" />
              </td>
            </tr>
            <tr v-else-if="!loading && requestLogs.length === 0">
              <td colspan="11">
                <EmptyState
                  variant="inline"
                  icon="mdi-text-box-search-outline"
                  title="暂无请求日志"
                  description="当前筛选条件下没有请求记录，可放宽时间范围或更换模型。"
                />
              </td>
            </tr>
            <tr v-for="log in requestLogs" :key="log.attemptId">
              <td class="whitespace-nowrap">{{ formatTime(log.timestamp) }}</td>
              <td>
                <UiBadge size="x-small" :color="entryColor(log.apiType)" variant="tonal">
                  {{ entryLabel(log.apiType) }}
                </UiBadge>
              </td>
              <td class="channel-cell">
                <div class="font-medium truncate" :title="log.channelName || `#${log.channelIndex}`">
                  {{ log.channelName || `#${log.channelIndex}` }}
                </div>
                <div class="text-xs text-muted-foreground truncate" :title="log.baseUrl || '--'">
                  {{ log.baseUrl || '--' }}
                </div>
              </td>
              <td class="whitespace-nowrap">
                <UiBadge size="x-small" :color="statusColor(log.status)" variant="tonal" class="whitespace-nowrap">
                  {{ formatStatus(log) }}
                </UiBadge>
                <div class="text-xs text-muted-foreground">{{ formatStatusMeta(log) }}</div>
              </td>
              <td class="model-cell" :title="modelSummary(log)">
                <div class="truncate">{{ log.transform || log.resolvedModel || log.model || '--' }}</div>
                <ResponseModelLine :log="log" compact />
                <div v-if="log.keyMask" class="text-xs text-muted-foreground truncate" :title="log.keyMask">
                  {{ log.keyMask }}
                </div>
              </td>
              <td class="whitespace-nowrap">
                <div>首 {{ formatDuration(log.firstTokenMs) }}</div>
                <div class="text-xs text-muted-foreground">总 {{ formatDuration(log.durationMs) }}</div>
              </td>
              <td
                class="whitespace-nowrap"
                :title="`输入总量（含缓存） ${logInputTotalTokens(log) ?? '--'} · 输出 ${log.outputTokens ?? '--'}`"
              >
                {{ formatPair(logInputTotalTokens(log), log.outputTokens) }}
                <div class="text-xs text-muted-foreground">
                  {{ formatPairPercent(logInputTotalTokens(log), log.outputTokens, 'I', 'O') }}
                </div>
              </td>
              <td
                class="whitespace-nowrap"
                :title="`缓存读取 ${log.cacheReadTokens ?? '--'} · 缓存创建 ${log.cacheCreationTokens ?? '--'}；命中率 = 缓存读取 / 输入总量（含缓存）`"
              >
                <div>{{ formatTokenCount(log.cacheReadTokens) }}</div>
                <div class="text-xs text-muted-foreground">命中 {{ formatCacheHitRate(log) }}</div>
              </td>
              <td class="whitespace-nowrap performance-cell">
                <div :title="tpsHint(log)">{{ formatTPS(log) }}</div>
                <div class="text-xs text-muted-foreground">TPM {{ formatTPM(log.tpm) }}</div>
              </td>
              <td class="error-cell">
                <button
                  v-if="log.errorType || log.errorMessage"
                  type="button"
                  class="error-summary"
                  aria-label="查看完整终止或失败原因"
                  @click="selectedFailure = log"
                >
                  <span class="error-summary__heading">
                    <span>{{ formatErrorType(log.errorType) }}</span>
                    <UiIcon size="16" aria-hidden="true">mdi-chevron-right</UiIcon>
                  </span>
                  <span v-if="log.errorMessage" class="error-summary__message">{{ log.errorMessage }}</span>
                </button>
                <span v-else class="text-muted-foreground">--</span>
              </td>
              <td class="action-cell">
                <TooltipButton
                  text="查看流量详情"
                  icon="mdi-text-box-search-outline"
                  aria-label="查看流量详情"
                  :disabled="!log.requestId"
                  @click="openCallDetail(log.requestId)"
                />
                <TooltipButton
                  text="查看详情日志"
                  icon="mdi-file-find-outline"
                  aria-label="查看详情日志"
                  :disabled="!log.requestId"
                  @click="openSystemLog(log.requestId)"
                />
              </td>
            </tr>
          </tbody>
        </UiTable>
        <div class="logs-table-footer">
          <span class="text-xs tabular-nums text-muted-foreground"
            >共 {{ totalLogs.toLocaleString() }} 条 · 第 {{ page }} / {{ totalPages }} 页</span
          >
          <div class="flex flex-wrap items-center gap-3">
            <UiSelect v-model="pageSize" :items="[25, 50, 100]" label="每页" class="page-size-select" />
            <UiPagination v-model="page" :length="totalPages" />
          </div>
        </div>
      </UiCard>
    </div>

    <div v-show="activeTab === 'stats'" class="stats-tab-panel">
      <RequestStatsPanel v-if="statsVisited" :paused="activeTab !== 'stats'" show-protocol @drill="applyStatsDrill" />
    </div>

    <RequestFailureDialog v-model="selectedFailure" @locate="openSystemLog" />
    <AppDialog v-model="callDetailOpen" title="请求流量详情" size="xl">
      <RequestLogDetail
        v-if="callDetailOpen"
        :request-id="callDetailId"
        :source-version="callDetailVersion"
        @locate="locateFromDetail"
      />
    </AppDialog>

    <SystemLogsPanel
      v-if="activeTab === 'system'"
      :request-id="systemRequestId"
      :highlight-request-id="highlightRequestId"
      @select="openSystemLog"
      @back="backToRequestTab"
    />
    <RuntimeLogsPanel v-if="runtimeVisited" v-show="activeTab === 'runtime'" />
    <ReviewPanel v-if="activeTab === 'review'" class="min-h-0 flex-1 overflow-y-auto" />

    <AppDialog
      v-model="purgeDialog"
      title="清理日志"
      :description="`永久删除${purgeScope === 'all' ? '全部日期' : purgeDate || '所选日期'}的运行日志、请求正文与请求记录。删除后不可恢复。`"
      size="sm"
      :busy="purging"
      :confirm="{
        text: purgeScope === 'all' ? '确认清理全部' : '确认清理该日',
        color: 'error',
        variant: 'flat',
        icon: 'mdi-delete',
        loading: purging,
        disabled: purgeScope === 'day' && !purgeDate
      }"
      @confirm="confirmPurge"
    >
      <UiToggleGroup v-model="purgeScope" class="mb-3">
        <UiButton value="day" size="small">按天清理</UiButton>
        <UiButton value="all" size="small">清理全部</UiButton>
      </UiToggleGroup>
      <UiSelect
        v-if="purgeScope === 'day'"
        v-model="purgeDate"
        :items="purgeDateItems"
        item-title="title"
        item-value="date"
        label="选择要清理的日期"
        :loading="purgeDatesLoading"
        no-data-text="数据库中暂无可清理的日志"
      />
      <UiAlert v-if="purgeError" type="error" class="mt-3">
        {{ purgeError }}
      </UiAlert>
    </AppDialog>
  </div>
</template>

<script setup lang="ts">
import { runWithBusy } from '@/shared/composables/runWithBusy'

import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiCard from '@/shared/ui/card/Card.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import UiTable from '@/shared/ui/data/Table.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, onMounted, reactive, ref, shallowRef, toRefs, watch } from 'vue'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import LogStorageStatus from '@/features/observability/components/log-panels/LogStorageStatus.vue'
import { useRoute, useRouter } from 'vue-router'
import RequestFailureDialog from '@/features/observability/components/log-panels/RequestFailureDialog.vue'
import SystemLogsPanel from '@/features/observability/components/log-panels/SystemLogsPanel.vue'
import RuntimeLogsPanel from '@/features/observability/components/log-panels/RuntimeLogsPanel.vue'
import { ReviewPanel } from '@/features/insights'
import RequestLogDetail from '@/features/observability/components/log-panels/RequestLogDetail.vue'
import RequestStatsPanel from '@/features/observability/components/stats/RequestStatsPanel.vue'
import {
  dimensionQuery,
  logProtocol,
  logProtocolOptions,
  logStatusItems,
  requestDimensions
} from '@/features/observability/utils/logFilters'
import { downloadCsv } from '@/features/observability/utils/exportCsv'
import ResponseModelLine from '@/features/observability/components/log-panels/ResponseModelLine.vue'
import { modelSummary, responseModelNotice } from '@/features/observability/utils/responseModel'
import { useLogsStore } from '@/features/observability/stores/logs'
import { formatDateTimeOr, toDateTimeLocal } from '@/shared/utils/datetime'
import { formatDuration, formatTokenCount } from '@/shared/utils/format'
import { cacheHitRate, totalInputTokens } from '@/shared/utils/tokens'
import type { LogAPIType, LogAvailableDate, RequestLogEntry, RequestStatsDrill } from '@/types'
import { observabilityApi } from '@/api/observability'

type TypeFilter = LogAPIType | ''
type LogsTab = 'request' | 'stats' | 'system' | 'runtime' | 'review'
type DatePreset = 'today' | 'yesterday' | 'all' | 'custom'

const typeItems = logProtocolOptions('全部')

const datePresetItems: Array<{ title: string; value: DatePreset }> = [
  { title: '今天', value: 'today' },
  { title: '昨天', value: 'yesterday' },
  { title: '全部', value: 'all' },
  { title: '自定义', value: 'custom' }
]

const route = useRoute()
const router = useRouter()

const routeValue = (key: string): string => String(route.query[key] || '')
const dimensions = reactive(
  requestDimensions({
    type: routeValue('type') as TypeFilter,
    channel: routeValue('channel'),
    model: routeValue('model'),
    status: routeValue('status'),
    errorType: routeValue('errorType'),
    upstream: routeValue('upstream'),
    keyMask: routeValue('keyMask')
  })
)
const logsStore = useLogsStore()
const callDetailOpen = ref(false)
const callDetailId = ref('')
const callDetailVersion = computed(() => {
  const attempts = requestLogs.value.filter(item => item.requestId === callDetailId.value)
  return JSON.stringify(attempts)
})
const datePreset = ref<DatePreset>('all')
const fromTime = ref('')
const toTime = ref('')
let exactCustomRange: DateRange | undefined
function setCustomRange(range: DateRange) {
  exactCustomRange = range
  datePreset.value = 'custom'
  fromTime.value = range.from ? toDateTimeLocal(range.from) : ''
  toTime.value = range.to ? toDateTimeLocal(range.to) : ''
}
const searchText = ref('')
const retriedFilter = ref('')
const streamFilter = ref('')
const advancedSummary = computed(() =>
  [
    dimensions.channel && `渠道 ${dimensions.channel}`,
    dimensions.model && `映射目标 ${dimensions.model}`,
    dimensions.upstream && `上游 ${dimensions.upstream}`,
    dimensions.errorType,
    dimensions.keyMask,
    retriedFilter.value && (retriedFilter.value === 'true' ? '已重试' : '未重试'),
    streamFilter.value && (streamFilter.value === 'true' ? '流式' : '非流式'),
    datePreset.value === 'custom' && `${fromTime.value || '不限'} 至 ${toTime.value || '不限'}`
  ]
    .filter(Boolean)
    .join(' · ')
)
const sortField = ref<'timestamp' | 'durationMs' | 'firstTokenMs' | 'inputTokens' | 'outputTokens' | 'totalTokens'>(
  'timestamp'
)
const sortOrder = ref<'asc' | 'desc'>('desc')
const page = ref(1)
const pageSize = ref(50)
const totalLogs = ref(0)
const totalPages = computed(() => Math.max(1, Math.ceil(totalLogs.value / pageSize.value)))
const booleanFilterItems = [
  { title: '全部', value: '' },
  { title: '是', value: 'true' },
  { title: '否', value: 'false' }
]
const sortItems = [
  { title: '按时间', value: 'timestamp' },
  { title: '按总耗时', value: 'durationMs' },
  { title: '按首字耗时', value: 'firstTokenMs' },
  { title: '按输入 Token（未缓存）', value: 'inputTokens' },
  { title: '按输出 Token', value: 'outputTokens' },
  { title: '按总 Token', value: 'totalTokens' }
]
const loading = ref(false)
const error = ref('')
const requestLogs = shallowRef<RequestLogEntry[]>([])
const selectedFailure = shallowRef<RequestLogEntry | null>(null)

const highlightRequestId = ref('')

const purgeDialog = ref(false)
const purgeScope = ref<'day' | 'all'>('day')
const purgeDate = ref('')
const purgeDates = ref<LogAvailableDate[]>([])
const purgeDatesLoading = ref(false)
const purging = computed(() => logsStore.purging)
const purgeError = ref('')

if (routeValue('from') || routeValue('to')) {
  setCustomRange({ from: routeValue('from'), to: routeValue('to') })
}

const activeTab = computed({
  get: (): LogsTab => {
    const tab = route.query.tab
    return tab === 'system' || tab === 'runtime' || tab === 'stats' || tab === 'review' ? tab : 'request'
  },
  set: (tab: LogsTab) => {
    const query = { ...route.query }
    if (tab !== 'review') delete query.session
    if (tab !== 'request') {
      query.tab = tab
      if (tab === 'runtime') delete query.id
    } else {
      delete query.tab
      delete query.id
    }
    router.replace({ query })
  }
})

const systemRequestId = computed(() => String(route.query.id || ''))

const returnFailure = shallowRef<RequestLogEntry | null>(null)
let returnDetail = false
const openSystemLog = (requestId: string) => {
  if (activeTab.value === 'request') {
    returnFailure.value = selectedFailure.value
    returnDetail = callDetailOpen.value
  }
  if (!requestId) return
  highlightRequestId.value = requestId
  router.replace({
    query: {
      ...route.query,
      tab: 'system',
      id: requestId
    }
  })
}

const backToRequestTab = () => {
  activeTab.value = 'request'
}
watch(activeTab, (tab, previous) => {
  if (previous !== 'system') return
  if (tab === 'request') {
    selectedFailure.value = returnFailure.value
    callDetailOpen.value = returnDetail
  }
  highlightRequestId.value = ''
  returnFailure.value = null
  returnDetail = false
})

const openCallDetail = (requestId: string) => {
  if (!requestId) return
  callDetailId.value = requestId
  callDetailOpen.value = true
}
const locateFromDetail = (requestId: string) => {
  openSystemLog(requestId)
  callDetailOpen.value = false
}

type DateRange = { from: string; to: string }

const dayRangeRFC = (offsetDays: number): DateRange => {
  const base = new Date()
  const from = new Date(base.getFullYear(), base.getMonth(), base.getDate() - offsetDays, 0, 0, 0)
  const to = new Date(base.getFullYear(), base.getMonth(), base.getDate() - offsetDays, 23, 59, 59, 999)
  return { from: from.toISOString(), to: to.toISOString() }
}

const customRangeRFC = (): DateRange | null => {
  if (!fromTime.value && !toTime.value) return { from: '', to: '' }
  // 下钻传入的时间可能包含秒和毫秒。日期控件以分钟显示，手动编辑前保留查询边界。
  const fromValue =
    exactCustomRange?.from && fromTime.value === toDateTimeLocal(exactCustomRange.from)
      ? exactCustomRange.from
      : fromTime.value
  const toValue =
    exactCustomRange?.to && toTime.value === toDateTimeLocal(exactCustomRange.to) ? exactCustomRange.to : toTime.value
  const from = fromValue ? new Date(fromValue) : null
  const to = toValue ? new Date(toValue) : null
  if (from && Number.isNaN(from.getTime())) {
    error.value = '开始时间无效'
    return null
  }
  if (to && Number.isNaN(to.getTime())) {
    error.value = '结束时间无效'
    return null
  }
  if (from && to && from > to) {
    error.value = '开始时间不能晚于结束时间'
    return null
  }
  return { from: from ? from.toISOString() : '', to: to ? to.toISOString() : '' }
}

const resolveDateRange = (): DateRange | null => {
  if (datePreset.value === 'today') return dayRangeRFC(0)
  if (datePreset.value === 'yesterday') return dayRangeRFC(1)
  if (datePreset.value === 'all') return { from: '', to: '' }
  return customRangeRFC()
}

const logReads = useLatestLoad(loading)
const loadLogs = async () => {
  const range = resolveDateRange()
  if (!range) {
    logReads.invalidate()
    return
  }
  error.value = ''
  return logReads.run(
    signal =>
      observabilityApi.getRequestLogs(
        {
          ...dimensionQuery(dimensions),
          limit: 50,
          page: page.value,
          pageSize: pageSize.value,
          from: range.from,
          to: range.to,
          q: searchText.value.trim(),
          retried: retriedFilter.value ? retriedFilter.value === 'true' : undefined,
          stream: streamFilter.value ? streamFilter.value === 'true' : undefined,
          sort: sortField.value,
          order: sortOrder.value
        },
        signal
      ),
    response => {
      requestLogs.value = response.logs || []
      totalLogs.value = response.total ?? response.logs?.length ?? 0
    },
    cause => {
      error.value = cause instanceof Error ? cause.message : '加载请求日志失败'
    }
  )
}

function isBufferedSpeedSample(log: RequestLogEntry): boolean {
  if (!log.tps || log.tps <= 0) return false
  if (log.tps > 2000) return true
  if (log.stream && log.firstTokenMs && log.firstTokenMs > 0 && log.durationMs - log.firstTokenMs < 200) return true
  return false
}

function formatTPS(log: RequestLogEntry): string {
  if (!log.tps || log.tps <= 0 || isBufferedSpeedSample(log)) return '--'
  return `${log.tps.toFixed(log.tps >= 100 ? 0 : 1)} /s`
}

function tpsHint(log: RequestLogEntry): string | undefined {
  return isBufferedSpeedSample(log) ? '上游缓冲后一次性返回，生成阶段耗时过短不计输出速度' : undefined
}

function exportCurrentPage() {
  downloadCsv(
    `模型调用-第${page.value}页.csv`,
    [
      '时间',
      '请求 ID',
      '尝试 ID',
      '入口',
      '状态',
      '渠道',
      '请求模型',
      '映射目标',
      '发往上游',
      '上游响应模型',
      '模型差异',
      '总耗时(ms)',
      '首字(ms)',
      '输入 Token（未缓存）',
      '输出 Token',
      '缓存创建',
      '缓存读取',
      '重试',
      '流式',
      '错误类型',
      '错误原因'
    ],
    requestLogs.value.map(log => [
      log.timestamp,
      log.requestId || '',
      log.attemptId || '',
      log.entry || log.apiType,
      log.status,
      log.channelName || '',
      log.model,
      log.resolvedModel || '',
      log.sentUpstreamModel || '',
      log.upstreamResponseModel || '',
      responseModelNotice(log),
      log.durationMs || '',
      log.firstTokenMs || '',
      log.inputTokens || 0,
      log.outputTokens || 0,
      log.cacheCreationTokens || 0,
      log.cacheReadTokens || 0,
      log.retried ? '是' : '否',
      log.stream ? '是' : '否',
      log.errorType || '',
      log.errorMessage || ''
    ])
  )
}

function resetCallFilters(filters: RequestStatsDrill = {}) {
  Object.assign(dimensions, requestDimensions(filters))
  searchText.value = ''
  retriedFilter.value = ''
  streamFilter.value = ''
}

function clearFilters() {
  datePreset.value = 'all'
  exactCustomRange = undefined
  fromTime.value = ''
  toTime.value = ''
  resetCallFilters()
  scheduleLoad()
}

const statsVisited = ref(false)
const runtimeVisited = ref(false)
const drilled = ref(false)
watch(
  activeTab,
  tab => {
    if (tab === 'stats') {
      statsVisited.value = true
      drilled.value = false
    }
    if (tab === 'runtime') runtimeVisited.value = true
  },
  { immediate: true }
)

function applyStatsDrill(filters: RequestStatsDrill) {
  drilled.value = true
  if (filters.from || filters.to) {
    setCustomRange({ from: filters.from || '', to: filters.to || '' })
  } else {
    datePreset.value = 'all'
    exactCustomRange = undefined
  }
  resetCallFilters(filters)
  activeTab.value = 'request'
  scheduleLoad()
}

const purgeDateItems = computed(() =>
  purgeDates.value.map(item => ({
    title: `${item.date}（${item.count} 条）`,
    date: item.date
  }))
)

const openPurgeDialog = async () => {
  purgeScope.value = 'day'
  purgeDialog.value = true
  purgeError.value = ''
  return runWithBusy(
    purgeDatesLoading,
    async () => {
      const response = await observabilityApi.getLogDates()
      purgeDates.value = response.dates || []
      if (!purgeDate.value && purgeDates.value.length > 0) {
        purgeDate.value = purgeDates.value[0].date
      }
    },
    err => {
      purgeError.value = err instanceof Error ? err.message : '加载可清理日期失败'
    }
  )
}

const confirmPurge = async () => {
  if (purging.value) return
  purgeError.value = ''
  try {
    const payload: { scope: 'all' | 'day'; date?: string } =
      purgeScope.value === 'all' ? { scope: 'all' } : { scope: 'day', date: purgeDate.value }
    const total = await logsStore.purgeLogs(payload)
    purgeDialog.value = false
    purgeDates.value = []
    purgeDate.value = ''
    callDetailOpen.value = false
    await loadLogs()
    runtimeVisited.value = false
    statsVisited.value = false
    drilled.value = false
    purgeNotice.value = `清理完成，共删除 ${total.toLocaleString()} 条日志记录`
  } catch (err) {
    purgeError.value = err instanceof Error ? err.message : '清理日志失败'
  }
}

const purgeNotice = ref('')
watch(purgeNotice, (value, _oldValue, onCleanup) => {
  if (!value) return
  const timer = window.setTimeout(() => {
    if (purgeNotice.value === value) purgeNotice.value = ''
  }, 6000)
  onCleanup(() => window.clearTimeout(timer))
})

const entryLabel = (value?: string) => logProtocol(value)?.title || value || '未知'
const entryColor = (value?: string) => logProtocol(value)?.color || 'secondary'

const statusColor = (status: string) => {
  if (status === 'completed') return 'success'
  if (status === 'cancelled') return 'warning'
  return 'error'
}

const formatStatus = (log: RequestLogEntry) => {
  if (log.status === 'cancelled') return '客户端中止'
  const label = log.status === 'completed' ? '成功' : '失败'
  return log.statusCode ? `${label} ${log.statusCode}` : label
}

const formatStatusMeta = (log: RequestLogEntry) => {
  const parts = [
    log.statusCode && log.status === 'cancelled' ? `上游 ${log.statusCode}` : '',
    log.stream ? 'stream' : 'normal'
  ]
  return parts.filter(Boolean).join(' · ')
}

const formatErrorType = (value?: string) => (value === 'client_cancelled' ? '客户端已中止' : value || 'error')

const formatTime = (value?: string) => formatDateTimeOr(value)

const formatPair = (left?: number, right?: number) => {
  if (typeof left !== 'number' && typeof right !== 'number') return '--'
  return `${formatTokenCount(left)} / ${formatTokenCount(right)}`
}
const formatPairPercent = (left?: number, right?: number, leftLabel = 'L', rightLabel = 'R') => {
  const leftValue = left || 0
  const rightValue = right || 0
  const total = leftValue + rightValue
  if (total <= 0) return '--'
  const leftPercent = ((leftValue / total) * 100).toFixed(1)
  const rightPercent = ((rightValue / total) * 100).toFixed(1)
  return `${leftLabel} ${leftPercent}% / ${rightLabel} ${rightPercent}%`
}
const formatTPM = (value?: number) => (value && value > 0 ? value.toFixed(1) : '--')
const logInputTotalTokens = (log: RequestLogEntry): number | undefined => {
  if (log.inputTotalTokens !== undefined) return log.inputTotalTokens
  if (log.inputTokens === undefined && log.cacheReadTokens === undefined && log.cacheCreationTokens === undefined)
    return undefined
  // 旧记录只能逐条按缓存明细估算，显示值与命中率必须共用同一个分母。
  return totalInputTokens(log.inputTokens, log.cacheReadTokens, log.cacheCreationTokens)
}
const formatCacheHitRate = (log: RequestLogEntry) => {
  const rate = cacheHitRate(log.inputTokens, log.cacheReadTokens, log.cacheCreationTokens, logInputTotalTokens(log))
  return rate === undefined ? '--' : `${rate.toFixed(1)}%`
}

const filterLoad = useDebouncedAction(() => {
  if (activeTab.value === 'request') void loadLogs()
}, 180)
function scheduleLoad(resetPage = true) {
  if (resetPage) page.value = 1
  filterLoad.schedule()
}
function resetAndLoad() {
  filterLoad.cancel()
  page.value = 1
  void loadLogs()
}

watch([...Object.values(toRefs(dimensions)), retriedFilter, streamFilter, sortField, sortOrder], () => scheduleLoad())
watch(searchText, () => scheduleLoad())
watch(datePreset, () => {
  if (datePreset.value !== 'custom') scheduleLoad()
})
watch([fromTime, toTime], () => {
  if (datePreset.value === 'custom') scheduleLoad()
})
watch([page, pageSize], () => scheduleLoad(false))
watch(activeTab, tab => {
  if (tab === 'request') scheduleLoad(false)
})
onMounted(() => {
  if (activeTab.value === 'request') void loadLogs()
})
</script>

<style scoped>
@reference "@/styles/index.css";

.request-logs-view {
  @apply flex flex-col gap-4;
  /* 视口高度减去顶栏与内容区上下内边距，表格在页面内滚动。 */
  @apply [height:calc(100dvh_-_var(--app-header-height)_-_var(--app-content-gap)_-_var(--app-content-gap))] min-h-0 overflow-hidden;
}

.logs-page-header {
  @apply grid [grid-template-columns:minmax(0,_1fr)_auto] items-center gap-x-6 gap-y-1 shrink-0 pb-3 border-b border-border;
}
.logs-page-header > :deep(.page-header) {
  @apply mb-0;
}
.logs-storage {
  @apply col-span-full min-w-0;
}
.logs-storage :deep(.storage-details) {
  @apply m-0;
}
.logs-storage :deep(summary) {
  @apply py-1;
}
.logs-storage :deep(.storage-details[open]) {
  @apply max-h-[25dvh] overflow-y-auto;
}

.logs-toolbar {
  @apply flex items-center justify-end min-w-0 p-0 shrink-0;
}

.logs-actions {
  @apply flex items-end gap-2 flex-wrap justify-start px-3 py-2.5 bg-card border border-border rounded-card;
}

.logs-tabs {
  @apply [flex:0_0_auto];
}

.logs-tabs :deep([role='tab']) {
  @apply [font-size:13px] font-semibold [letter-spacing:0] min-w-22;
}

.date-preset-select,
.type-filter-select {
  @apply [flex:0_1_152px] min-w-32;
}
.logs-count {
  @apply [flex:1] whitespace-nowrap self-center;
}

.system-tab-active > :deep(.system-logs-panel) {
  @apply [flex:1_1_auto] min-h-0;
}

.request-tab-panel {
  @apply [flex:1_1_auto] min-h-0 flex flex-col overflow-y-auto pr-0.5;
}

.stats-tab-panel {
  @apply [flex:1_1_auto] min-h-0 p-0.5 overflow-y-auto;
}
.log-search-field {
  @apply [flex:1_1_240px] min-w-52;
}
.sort-order-button {
  @apply min-h-9;
}
.advanced-filters {
  @apply shrink-0 [padding:7px_12px] text-muted-foreground [border:1px_solid_color-mix(in_srgb,_var(--outline)_20%,_transparent)] rounded-control [background:color-mix(in_srgb,_var(--surface-bright)_30%,_transparent)];
}
.advanced-filters summary {
  overflow-wrap: anywhere;
  @apply [font-size:12px] cursor-pointer [user-select:none];
}
.advanced-filters__grid {
  @apply grid [grid-template-columns:repeat(auto-fit,_minmax(180px,_1fr))] gap-2.5 items-center pt-2.5;
}
.logs-table-footer {
  @apply flex items-center justify-between gap-3 flex-wrap border-t border-border bg-muted/15 px-3.5 py-2;
}
.page-size-select {
  @apply w-22.5 [flex:0_0_90px];
}
.performance-cell {
  @apply min-w-23;
}

.action-cell {
  @apply whitespace-nowrap;
}

.logs-table-card {
  @apply flex flex-col [flex:1] min-h-0 overflow-hidden;
}

.request-logs-table {
  @apply [flex:1] min-h-0;
}
.request-logs-table :deep(table) {
  @apply min-w-280;
}
.request-tab-panel .logs-actions {
  @apply shrink-0;
}

.request-logs-table :deep(th) {
  @apply text-xs font-medium text-muted-foreground bg-muted/45 whitespace-nowrap py-2;
}

.request-logs-table :deep(td) {
  @apply [vertical-align:middle] [font-size:12.5px] leading-tight py-1.5 tabular-nums;
}

.error-summary {
  @apply flex flex-col gap-0.5 w-full min-h-8 p-0 text-left rounded-badge;
}
.error-summary__heading {
  @apply flex items-center justify-between gap-2 font-semibold text-foreground;
}
.error-summary__heading > span {
  @apply min-w-0 truncate;
}
.error-summary__heading .ui-icon {
  @apply shrink-0 text-muted-foreground;
}
.error-summary:hover .error-summary__heading {
  @apply text-primary;
}
.error-summary__message {
  @apply truncate text-muted-foreground [font-size:0.75rem] [line-height:1.35];
}

.channel-cell,
.error-cell {
  @apply min-w-36 max-w-56;
}
.model-cell {
  @apply min-w-52 max-w-80;
}

.dialog-title {
  @apply font-bold;
}

@media (max-width: 600px) {
  .request-logs-view {
    @apply min-h-120;
  }
  .date-preset-select,
  .type-filter-select {
    @apply [flex:1_1_140px];
  }
}

@media (max-width: 900px) {
  .logs-page-header {
    @apply grid-cols-1 gap-y-2;
  }
  .logs-toolbar {
    @apply justify-start overflow-x-auto;
  }
  .logs-tabs {
    @apply w-full;
  }
  .logs-tabs :deep([role='tab']) {
    @apply min-w-0 flex-1;
  }

  .logs-actions {
    @apply justify-start;
  }
}
</style>
