<template>
  <section class="breakdown-panel" aria-label="维度排行">
    <div class="breakdown-header">
      <div>
        <h3>维度排行</h3>
        <p v-if="tab === 'keys'">相同密钥掩码合并统计</p>
      </div>
      <UiSelect v-model="sort" :items="sortItems" label="排序" class="breakdown-sort" />
    </div>
    <div class="breakdown-dimensions" aria-label="统计维度">
      <UiButton
        v-for="dimension in dimensions"
        :key="dimension.key"
        :variant="tab === dimension.key ? 'tonal' : 'text'"
        :color="tab === dimension.key ? 'primary' : undefined"
        :aria-pressed="tab === dimension.key"
        size="small"
        @click="tab = dimension.key"
        >{{ dimension.label }}
        <span class="metric-context">{{ formatStatNumber(stats[dimension.key]?.length) }}</span></UiButton
      >
    </div>
    <div class="breakdown-tools">
      <UiInput
        v-model="search"
        type="search"
        :label="`搜索${heading}`"
        density="compact"
        hide-details
        class="breakdown-search"
      />
      <UiSelect v-model="pageSize" :items="pageSizeItems" label="每页" class="breakdown-size" />
      <UiButton
        size="small"
        variant="text"
        prepend-icon="mdi-download"
        :disabled="loading || !rows.length"
        @click="exportRows"
        >导出{{ heading }}</UiButton
      >
    </div>
    <EmptyState
      v-if="!rows.length"
      variant="inline"
      icon="mdi-chart-box-outline"
      :title="search ? '没有匹配项' : '暂无维度数据'"
    />
    <div v-else class="breakdown-table-wrap" :aria-busy="loading">
      <table class="breakdown-table">
        <thead>
          <tr>
            <th>{{ heading }}</th>
            <th>尝试 / 占比</th>
            <th>成功 / 成功率</th>
            <th>未成功 / 比例</th>
            <th>输入总量（含缓存）</th>
            <th>输出 Token</th>
            <th>总 Token</th>
            <th>平均耗时</th>
            <th aria-label="操作"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in pageRows" :key="row.name">
            <td class="dimension-cell">
              <button type="button" :disabled="loading || !row.name" @click="select(row.name, false)">
                {{ displayName(row.name) }}
              </button>
              <div class="dimension-bar" aria-hidden="true">
                <span :style="{ width: `${share(row.requestCount)}%` }"></span>
              </div>
            </td>
            <td>
              {{ formatStatNumber(row.requestCount) }}
              <span class="metric-context">{{ formatStatPercent(share(row.requestCount)) }}</span>
            </td>
            <td>
              {{ formatStatNumber(row.successCount) }}
              <span class="metric-context">{{ formatStatPercent(row.successRate) }}</span>
            </td>
            <td :class="{ 'has-failure': row.failureCount > 0 }">
              {{ formatStatNumber(row.failureCount) }}
              <span class="metric-context">{{ formatStatPercent(100 - row.successRate) }}</span>
            </td>
            <td>{{ formatStatNumber(row.inputTokens) }}</td>
            <td>{{ formatStatNumber(row.outputTokens) }}</td>
            <td>{{ formatStatNumber(row.totalTokens) }}</td>
            <td>{{ formatStatMs(row.avgDurationMs) }}</td>
            <td>
              <UiButton
                size="x-small"
                variant="text"
                color="primary"
                :disabled="loading || !row.name"
                @click="select(row.name, true)"
                >查看日志</UiButton
              >
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="breakdown-footer">
      <span aria-live="polite"
        >{{ formatStatNumber(rows.length) }} 项<span v-if="search">
          / 共 {{ formatStatNumber(stats[tab]?.length) }} 项</span
        ></span
      >
      <UiPagination
        v-if="pageCount > 1"
        :model-value="currentPage"
        :length="pageCount"
        @update:model-value="page = $event"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiPagination from '@/shared/ui/data/Pagination.vue'
import { computed, ref, watch } from 'vue'
import type { RequestStatsDimensionSort, RequestStatsResponse } from '@/types/metrics'
import { formatStatMs, formatStatNumber, formatStatPercent } from '@/features/observability/utils/statsFormat'
import { logStatusLabel } from '@/features/observability/utils/logFilters'
import { downloadCsv } from '@/features/observability/utils/exportCsv'
import { errorDescription } from '@/shared/utils/requestErrors'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'

const dimensions = [
  { key: 'channels', label: '渠道' },
  { key: 'models', label: '模型' },
  { key: 'errors', label: '错误类型' },
  { key: 'protocols', label: '入口协议' },
  { key: 'statuses', label: '状态' },
  { key: 'upstreams', label: '上游地址' },
  { key: 'keys', label: '密钥掩码' }
] as const

export type StatsBreakdownKind = (typeof dimensions)[number]['key']
const props = defineProps<{ stats: RequestStatsResponse; loading: boolean }>()
const emit = defineEmits<{ select: [payload: { kind: StatsBreakdownKind; name: string; drill: boolean }] }>()
const sort = defineModel<RequestStatsDimensionSort>('sort', { required: true })
const sortItems = [
  { title: '未成功次数', value: 'failures' },
  { title: '未成功比例', value: 'failureRate' },
  { title: '尝试次数', value: 'volume' },
  { title: 'Token 用量', value: 'tokens' },
  { title: '平均耗时', value: 'duration' }
]
const tab = ref<StatsBreakdownKind>('channels')
const search = ref('')
const page = ref(1)
const pageSize = ref(20)
const pageSizeItems = [20, 50, 100].map(value => ({ title: `${value} 项`, value }))
const nameCollator = new Intl.Collator('zh-CN', { numeric: true })
const sortedRows = computed(() => {
  const source = props.stats[tab.value] ?? []
  return [...source].sort((a, b) => {
    let difference = 0
    switch (sort.value) {
      case 'failures':
        difference = b.failureCount - a.failureCount || b.requestCount - a.requestCount
        break
      case 'failureRate':
        difference = a.successRate - b.successRate || b.requestCount - a.requestCount
        break
      case 'tokens':
        difference = b.totalTokens - a.totalTokens
        break
      case 'duration':
        difference = b.avgDurationMs - a.avgDurationMs
        break
      default:
        difference = b.requestCount - a.requestCount
    }
    return difference || nameCollator.compare(a.name, b.name)
  })
})
const rows = computed(() => {
  const query = search.value.trim().toLocaleLowerCase()
  return query
    ? sortedRows.value.filter(row => displayName(row.name).toLocaleLowerCase().includes(query))
    : sortedRows.value
})
const pageCount = computed(() => Math.max(1, Math.ceil(rows.value.length / pageSize.value)))
const currentPage = computed(() => Math.min(page.value, pageCount.value))
const pageRows = computed(() =>
  rows.value.slice((currentPage.value - 1) * pageSize.value, currentPage.value * pageSize.value)
)
watch([tab, search, sort, pageSize], () => {
  page.value = 1
})
watch(tab, () => {
  search.value = ''
})
const heading = computed(() => dimensions.find(dimension => dimension.key === tab.value)?.label)
const share = (count: number) =>
  props.stats.summary.totalRequests ? (count / props.stats.summary.totalRequests) * 100 : 0

function displayName(name: string) {
  if (tab.value === 'statuses') return logStatusLabel(name)
  if (tab.value === 'errors') return errorDescription(name) || '未记录错误类型'
  return name || '未记录'
}

const select = (name: string, drill: boolean) => emit('select', { kind: tab.value, name, drill })
function exportRows() {
  downloadCsv(
    `调用统计-${heading.value}.csv`,
    [
      heading.value || '名称',
      '上游尝试',
      '占比(%)',
      '成功',
      '成功率(%)',
      '未成功',
      '输入总量（含缓存）',
      '输出 Token',
      '总 Token',
      '平均耗时(ms)'
    ],
    rows.value.map(row => [
      tab.value === 'errors' ? row.name : displayName(row.name),
      row.requestCount,
      share(row.requestCount),
      row.successCount,
      row.successRate,
      row.failureCount,
      row.inputTokens,
      row.outputTokens,
      row.totalTokens,
      row.avgDurationMs
    ])
  )
}
</script>

<style scoped>
@reference "@/styles/index.css";

.breakdown-panel {
  @apply min-w-0 [padding:14px_16px] [border:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)] rounded-card [background:var(--surface)];
}
.breakdown-header {
  @apply flex items-center justify-between gap-2.5 flex-wrap;
}
.breakdown-sort {
  @apply max-w-40 [flex:1_0_148px];
}
.breakdown-dimensions {
  @apply flex flex-wrap [gap:3px] [margin:10px_0_5px];
}
.breakdown-tools {
  @apply flex flex-wrap items-end gap-3 my-3;
}
.breakdown-search {
  @apply flex-1 min-w-40;
}
.breakdown-size {
  @apply w-24;
}
.breakdown-footer {
  @apply flex items-center justify-between flex-wrap gap-3 mt-3 text-xs text-muted-foreground;
}
h3 {
  @apply m-0 [font-size:15px];
}
p {
  @apply [margin:3px_0_0] text-muted-foreground [font-size:12px];
}
.breakdown-table-wrap {
  @apply overflow-x-auto;
}
.breakdown-table {
  @apply w-full min-w-240 [border-collapse:collapse] [font-size:12px];
}
th,
td {
  @apply [padding:7px_8px] [border-bottom:1px_solid_color-mix(in_srgb,_var(--outline)_14%,_transparent)];
}
th {
  @apply text-muted-foreground font-medium text-start;
}
td {
  @apply tabular-nums whitespace-nowrap;
}
th:nth-child(n + 2),
td:nth-child(n + 2) {
  @apply text-end;
}
tbody tr:last-child td {
  @apply [border-bottom:0];
}
tbody tr:hover {
  @apply [background:color-mix(in_srgb,_var(--primary)_4%,_transparent)];
}
.dimension-cell {
  @apply min-w-48 max-w-96 [width:26%] whitespace-normal;
}
.dimension-cell button {
  @apply block w-full font-semibold text-start whitespace-normal [overflow-wrap:anywhere] cursor-pointer focus-visible:outline-2 focus-visible:outline-primary disabled:cursor-default;
}
.dimension-cell button:hover {
  @apply text-primary;
}
.dimension-bar {
  @apply [height:3px] mt-1 overflow-hidden [background:color-mix(in_srgb,_var(--foreground)_8%,_transparent)] rounded-badge;
}
.dimension-bar span {
  @apply block h-full [background:color-mix(in_srgb,_var(--primary)_70%,_transparent)];
}
.metric-context {
  @apply ms-1.5 text-muted-foreground;
}
.has-failure {
  @apply text-destructive;
}
</style>
