<template>
  <section class="request-stats" :class="{ compact }">
    <div class="stats-toolbar">
      <div class="stats-filters">
        <UiToggleGroup v-model="selectedDuration" class="duration-toggle">
          <UiButton v-for="item in durationItems" :key="item.value" :value="item.value" size="small">{{
            item.title
          }}</UiButton>
        </UiToggleGroup>
        <template v-if="selectedDuration === 'custom'">
          <UiInput v-model="fromTime" type="datetime-local" label="开始时间" density="compact" hide-details />
          <UiInput v-model="toTime" type="datetime-local" label="结束时间" density="compact" hide-details />
          <UiButton color="primary" size="small" variant="flat" @click="applyCustomRange">应用范围</UiButton>
        </template>
        <UiButton
          size="small"
          :variant="showFilters || activeFilterCount ? 'tonal' : 'outlined'"
          :color="activeFilterCount ? 'primary' : undefined"
          prepend-icon="mdi-filter-variant"
          :aria-expanded="showFilters"
          @click="showFilters = !showFilters"
        >
          {{ showFilters ? '收起筛选' : '筛选' }}{{ activeFilterCount ? ` · ${activeFilterCount}` : '' }}
        </UiButton>
        <UiSwitch v-model="comparePrevious" label="对比上期" class="compare-switch" />
      </div>
      <div v-if="showTitle || !compact" class="stats-actions">
        <UiSelect v-model="autoRefreshSeconds" :items="refreshItems" label="自动刷新" class="refresh-select" />
        <UiButton
          variant="outlined"
          size="small"
          prepend-icon="mdi-download"
          :disabled="loading || !stats?.dataPoints.length"
          @click="exportStats"
          >导出</UiButton
        >
        <UiButton variant="outlined" size="small" prepend-icon="mdi-refresh" :loading="loading" @click="refreshData()"
          >刷新</UiButton
        >
        <UiButton
          size="small"
          color="primary"
          variant="tonal"
          prepend-icon="mdi-text-box-search-outline"
          :disabled="loading || !stats"
          @click="openLogs()"
          >查看日志</UiButton
        >
      </div>
    </div>
    <div v-if="activeFilters.length" class="active-filters" aria-label="已选筛选">
      <UiButton
        v-for="filter in activeFilters"
        :key="filter.key"
        size="small"
        variant="tonal"
        :aria-label="`移除${filter.label}筛选：${filter.value}`"
        @click="clearDimension(filter.key)"
      >
        <span>{{ filter.label }}：{{ filter.value }}</span
        ><span aria-hidden="true">×</span>
      </UiButton>
      <UiButton size="small" variant="outlined" @click="clearFilters">全部清除</UiButton>
    </div>
    <div v-if="showFilters" class="stats-filters extra-filters">
      <UiSelect
        v-if="showProtocol"
        v-model="dimensions.type"
        :items="protocolItems"
        label="协议"
        placeholder="全部协议"
        clearable
        class="filter-field"
      />
      <UiSelect
        v-model="dimensions.channel"
        searchable
        :items="stats?.facets.channels || []"
        label="渠道"
        placeholder="全部渠道"
        clearable
        class="filter-field"
      />
      <UiSelect
        v-model="dimensions.model"
        searchable
        :items="stats?.facets.models || []"
        label="模型"
        placeholder="全部模型"
        clearable
        class="filter-field"
      />
      <UiSelect v-model="dimensions.status" :items="logStatusItems" label="状态" class="filter-field" />
      <UiSelect
        v-model="dimensions.errorType"
        :items="stats?.errors.map(item => item.name) || []"
        label="错误类型"
        placeholder="全部错误"
        clearable
        class="filter-field"
      />
      <UiSelect
        v-model="dimensions.upstream"
        searchable
        creatable
        :items="stats?.upstreams?.map(item => item.name) || []"
        label="上游地址"
        placeholder="全部地址"
        clearable
        class="filter-field"
      />
      <UiSelect
        v-model="dimensions.keyMask"
        searchable
        creatable
        :items="stats?.keys?.map(item => item.name) || []"
        label="密钥掩码"
        placeholder="全部密钥"
        clearable
        class="filter-field"
      />
      <UiButton size="small" variant="text" :disabled="!activeFilterCount" @click="clearFilters">清除筛选</UiButton>
    </div>

    <UiAlert v-if="errorMessage" type="error" class="my-3" closable @click:close="errorMessage = ''">
      {{ errorMessage }}<span v-if="stats">；下方保留上一次成功加载的数据。</span>
    </UiAlert>
    <UiProgress :active="loading" :indeterminate="loading" color="primary" height="2" class="mt-3" />

    <template v-if="stats">
      <StatsMetricCards
        :summary="stats.summary"
        :previous="comparePrevious ? stats.previousSummary : undefined"
        :compact="compact"
        class="mt-3"
      />
      <StatsTrendChart
        v-model:mode="trendMode"
        :points="stats.dataPoints"
        :loading="loading"
        :from="stats.from"
        :to="stats.to"
        :compact="compact"
        class="mt-3"
        @point-select="drillPoint"
      />
      <StatsBreakdown
        v-if="!compact"
        v-model:sort="dimensionSort"
        :stats="stats"
        :loading="loading"
        class="mt-3"
        @select="selectDimension"
      />
      <div class="stats-footnote">
        <span
          >粒度 {{ stats.interval }} · 保留 {{ stats.retentionDays }} 天 · 更新 {{ formatDateTime(lastUpdated) }}</span
        >
        <span>{{ formatDateTime(stats.from) }} — {{ formatDateTime(stats.to) }}</span>
      </div>
    </template>
    <div v-else-if="loading" class="stats-initial-loading">
      <UiSpinner color="primary" /><span>正在汇总调用记录…</span>
    </div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiProgress from '@/shared/ui/feedback/Progress.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { computed, onMounted, reactive, ref, shallowRef, toRefs, watch } from 'vue'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import type { LogAPIType, RequestStatsDrill, RequestStatsParams, RequestStatsResponse, StatsDuration } from '@/types'
import { observabilityApi } from '@/api/observability'
import type { RequestStatsDimensionSort } from '@/types/metrics'
import StatsMetricCards from '@/features/observability/components/stats/StatsMetricCards.vue'
import StatsTrendChart, { type StatsTrendMode } from '@/features/observability/components/stats/StatsTrendChart.vue'
import StatsBreakdown, { type StatsBreakdownKind } from '@/features/observability/components/stats/StatsBreakdown.vue'
import {
  dimensionQuery,
  logProtocolOptions,
  logStatusItems,
  requestDimensions
} from '@/features/observability/utils/logFilters'
import { downloadCsv } from '@/features/observability/utils/exportCsv'
import { formatDateTime, toDateTimeLocal } from '@/shared/utils/datetime'
import { useAuthStore } from '@/shared/stores/auth'

const props = withDefaults(
  defineProps<{
    apiType?: LogAPIType | ''
    compact?: boolean
    paused?: boolean
    showTitle?: boolean
    showProtocol?: boolean
    defaultDuration?: Exclude<StatsDuration, 'custom'>
  }>(),
  { apiType: '', compact: false, showTitle: true, showProtocol: false, defaultDuration: '24h' }
)
const emit = defineEmits<{ drill: [filters: RequestStatsDrill] }>()
const auth = useAuthStore()

const durationItems: Array<{ title: string; value: StatsDuration }> = [
  { title: '1h', value: '1h' },
  { title: '6h', value: '6h' },
  { title: '24h', value: '24h' },
  { title: '今日', value: 'today' },
  { title: '7天', value: '7d' },
  { title: '30天', value: '30d' },
  { title: '自定义', value: 'custom' }
]
const protocolItems = logProtocolOptions()
const refreshItems = [
  { title: '关闭', value: 0 },
  { title: '5 秒', value: 5 },
  { title: '15 秒', value: 15 },
  { title: '30 秒', value: 30 },
  { title: '60 秒', value: 60 }
]

const loaded = shallowRef<{ result: RequestStatsResponse; filters: RequestStatsDrill } | null>(null)
const stats = computed(() => loaded.value?.result ?? null)
const loading = ref(false)
const lastUpdated = ref(0)
const errorMessage = ref('')
const selectedDuration = ref<StatsDuration>(props.defaultDuration)
const dimensions = reactive(requestDimensions({ type: props.apiType }))
const showFilters = ref(false)
const dimensionSort = ref<RequestStatsDimensionSort>('failures')
const filterLabels: Record<keyof typeof dimensions, string> = {
  type: '协议',
  channel: '渠道',
  model: '模型',
  status: '状态',
  errorType: '错误类型',
  upstream: '上游',
  keyMask: '密钥'
}
const activeFilters = computed(() =>
  (Object.keys(filterLabels) as Array<keyof typeof dimensions>)
    .filter(key => dimensions[key] && (key !== 'type' || dimensions.type !== props.apiType))
    .map(key => ({ key, label: filterLabels[key], value: dimensions[key] }))
)
const activeFilterCount = computed(() => activeFilters.value.length)

function clearDimension(key: keyof typeof dimensions) {
  if (key === 'type') dimensions.type = props.apiType
  else if (key === 'status') dimensions.status = ''
  else dimensions[key] = null
}

function clearFilters() {
  Object.assign(dimensions, requestDimensions({ type: props.apiType }))
}

const comparePrevious = ref(true)
const trendMode = ref<StatsTrendMode>('traffic')
const autoRefreshSeconds = ref(0)
const fromTime = ref(toDateTimeLocal(Date.now() - 3600000))
const toTime = ref(toDateTimeLocal(Date.now()))
const appliedDuration = ref<StatsDuration>(props.defaultDuration)
const appliedRange = shallowRef<{ from: string; to: string } | null>(null)
const statsReads = useLatestLoad(loading)
const queries = useDebouncedAction(() => loadStats(), 200)

function readPreferences() {
  if (typeof window === 'undefined') return
  try {
    const key = `requestStats:${props.apiType || 'all'}`
    const savedDuration = window.localStorage.getItem(`${key}:duration`) as StatsDuration | null
    if (savedDuration && savedDuration !== 'custom' && durationItems.some(item => item.value === savedDuration))
      selectedDuration.value = savedDuration
    const savedMode = window.localStorage.getItem(`${key}:mode`) as StatsTrendMode | null
    if (savedMode && ['traffic', 'tokens', 'cache', 'latency', 'errors', 'rates'].includes(savedMode))
      trendMode.value = savedMode
  } catch {
    /* 隐私模式下使用默认偏好 */
  }
}
function savePreference(name: string, value: string) {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(`requestStats:${props.apiType || 'all'}:${name}`, value)
  } catch {
    /* 存储不可用时不影响查询 */
  }
}

function queryParams(filters: RequestStatsDrill): RequestStatsParams {
  const params: RequestStatsParams = { ...filters, compare: comparePrevious.value }
  const duration = appliedDuration.value
  if (duration !== 'custom') {
    params.duration = duration
    return params
  }

  if (!appliedRange.value) throw new Error('请先应用自定义时间范围')
  params.from = appliedRange.value.from
  params.to = appliedRange.value.to
  return params
}

async function loadStats(silent = false) {
  if (silent && (statsReads.inFlight() || queries.pending())) return
  queries.cancel()
  errorMessage.value = ''
  return statsReads.run(
    async signal => {
      const filters = dimensionQuery(dimensions)
      const result = await observabilityApi.getRequestStats(queryParams(filters), signal)
      return { result, filters }
    },
    snapshot => {
      loaded.value = snapshot
      lastUpdated.value = Date.now()
    },
    error => {
      errorMessage.value = error instanceof Error ? error.message : '读取调用统计失败'
    },
    silent
  )
}
function scheduleLoad() {
  // 筛选连动只查询最终状态，并立即禁止旧请求回填。
  statsReads.invalidate(false)
  loading.value = true
  queries.schedule()
}
function applyCustomRange() {
  const from = new Date(fromTime.value)
  const to = new Date(toTime.value)
  if (!fromTime.value || !toTime.value || Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) {
    errorMessage.value = '请选择有效的自定义开始和结束时间'
    return
  }
  if (from >= to) {
    errorMessage.value = '开始时间必须早于结束时间'
    return
  }
  if (to.getTime() - from.getTime() > 366 * 86400000) {
    errorMessage.value = '单次统计范围不能超过 366 天'
    return
  }
  appliedRange.value = { from: from.toISOString(), to: to.toISOString() }
  appliedDuration.value = 'custom'
}
function openLogs(extra: RequestStatsDrill = {}) {
  const snapshot = loaded.value
  if (!snapshot || loading.value) return
  emit('drill', { ...snapshot.filters, from: snapshot.result.from, to: snapshot.result.to, ...extra })
}
function drillPoint(index: number) {
  const result = stats.value
  const point = result?.dataPoints?.[index]
  if (!result || !point) return
  const next = result.dataPoints[index + 1]
  openLogs({
    from: point.timestamp,
    to: next ? new Date(new Date(next.timestamp).getTime() - 1).toISOString() : result.to
  })
}
const breakdownFields = {
  channels: 'channel',
  models: 'model',
  errors: 'errorType',
  protocols: 'type',
  statuses: 'status',
  upstreams: 'upstream',
  keys: 'keyMask'
} satisfies Record<StatsBreakdownKind, keyof typeof dimensions>

function selectDimension({ kind, name, drill }: { kind: StatsBreakdownKind; name: string; drill: boolean }) {
  const change = { [breakdownFields[kind]]: name }
  if (drill) {
    openLogs(change)
    return
  }
  showFilters.value = true
  Object.assign(dimensions, change)
}
function exportStats() {
  if (!stats.value) return
  downloadCsv(
    `调用统计-${toDateTimeLocal(stats.value.from).replace(/:/g, '-')}.csv`,
    [
      '时间',
      '上游尝试',
      '成功',
      '成功率(%)',
      '失败/中止',
      '输入总量（含缓存）',
      '输出 Token',
      '缓存创建',
      '缓存读取',
      '重试',
      '平均耗时(ms)',
      '平均首字(ms)'
    ],
    stats.value.dataPoints.map(point => [
      point.timestamp,
      point.requestCount,
      point.successCount,
      point.requestCount ? point.successRate : null,
      point.failureCount,
      point.inputTokens,
      point.outputTokens,
      point.cacheCreationTokens,
      point.cacheReadTokens,
      point.retriedCount,
      point.avgDurationMs,
      point.avgFirstTokenMs
    ])
  )
}

readPreferences()
appliedDuration.value = selectedDuration.value

watch([...Object.values(toRefs(dimensions)), comparePrevious, appliedDuration, appliedRange], scheduleLoad)
watch(selectedDuration, value => {
  savePreference('duration', value)
  if (value !== 'custom') appliedDuration.value = value
})
watch(trendMode, value => savePreference('mode', value))
watch(autoRefreshSeconds, (seconds, _previous, onCleanup) => {
  if (!seconds) return
  const timer = window.setInterval(() => {
    if (!props.paused && !document.hidden && !loading.value) void loadStats(true)
  }, seconds * 1000)
  onCleanup(() => window.clearInterval(timer))
})
watch(
  () => props.apiType,
  value => {
    Object.assign(dimensions, requestDimensions({ type: value }))
    loaded.value = null
    selectedDuration.value = props.defaultDuration
    trendMode.value = 'traffic'
    readPreferences()
    appliedDuration.value = selectedDuration.value
    scheduleLoad()
  }
)
watch(
  () => auth.generation,
  () => {
    statsReads.invalidate()
    queries.cancel()
    loaded.value = null
    errorMessage.value = ''
    autoRefreshSeconds.value = 0
  },
  { flush: 'sync' }
)
onMounted(() => {
  void loadStats()
})

async function refreshData(silent = false) {
  await loadStats(silent)
}
function startAutoRefresh() {
  if (!autoRefreshSeconds.value) autoRefreshSeconds.value = 15
}
function stopAutoRefresh() {
  autoRefreshSeconds.value = 0
}
defineExpose({ refreshData, startAutoRefresh, stopAutoRefresh })
</script>

<style scoped>
@reference "@/styles/index.css";

.request-stats {
  @apply min-w-0;
}
.stats-toolbar {
  @apply flex flex-wrap items-center justify-between gap-2.5 p-2.5 [border:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)] rounded-card [background:color-mix(in_srgb,_var(--surface-bright)_35%,_transparent)];
}
.stats-actions {
  @apply flex items-center justify-end gap-2 flex-wrap ml-auto;
}
.refresh-select {
  @apply w-28 [flex:0_0_112px];
}
.stats-filters {
  @apply flex items-center gap-2 flex-wrap;
}
.extra-filters {
  @apply mt-2 p-3 [border:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)] rounded-card [background:color-mix(in_srgb,_var(--surface-bright)_35%,_transparent)];
}
.active-filters {
  @apply flex flex-wrap gap-2 mt-2;
}
.active-filters :deep(.ui-button) {
  @apply max-w-full h-auto text-start whitespace-normal [overflow-wrap:anywhere];
}
.active-filters :deep(.ui-button > span:first-child) {
  @apply min-w-0;
}
.duration-toggle {
  @apply shrink-0;
}
.filter-field {
  @apply [flex:1_1_145px] [min-width:135px] max-w-55;
}
.compare-switch {
  @apply [flex:0_0_auto] ml-1;
}
.stats-footnote {
  @apply flex justify-between gap-3 flex-wrap mt-2.5 text-muted-foreground [font-size:11px];
}
.stats-initial-loading {
  @apply flex items-center justify-center gap-3 min-h-55 text-muted-foreground;
}
@media (max-width: 900px) {
  .stats-heading {
    @apply items-start flex-col;
  }
  .stats-actions {
    @apply justify-start ml-0;
  }
  .duration-toggle {
    @apply max-w-full overflow-x-auto;
  }
}
@media (max-width: 600px) {
  .stats-filters {
    @apply items-stretch;
  }
  .stats-filters > :deep(.ui-field-root),
  .stats-filters > :deep(.ui-button) {
    @apply [flex:1_1_140px] [max-width:none];
  }
  .refresh-select {
    @apply [flex-basis:100px];
  }
}
</style>
