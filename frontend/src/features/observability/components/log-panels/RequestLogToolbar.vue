<template>
  <div class="logs-actions mb-2.5">
    <UiInput
      :model-value="filters.searchText"
      aria-label="搜索请求日志"
      placeholder="搜索请求、会话、渠道、模型或错误"
      prepend-inner-icon="mdi-magnify"
      density="compact"
      hide-details
      clearable
      class="log-search-field"
      @update:model-value="filters.searchText = $event ?? ''"
      @keydown.enter.prevent="!$event.isComposing && emit('search')"
    />
    <UiSelect v-model="filters.datePreset" :items="datePresetItems" label="时间范围" class="date-preset-select" />
    <UiSelect v-model="filters.dimensions.type" :items="typeItems" label="入口类型" class="type-filter-select" />
    <UiSelect v-model="filters.dimensions.status" :items="logStatusItems" label="状态" class="type-filter-select" />
    <UiSelect v-model="filters.sortField" :items="sortItems" label="排序字段" class="type-filter-select" />
    <UiButton
      variant="outlined"
      size="small"
      class="sort-order-button"
      @click="filters.sortOrder = filters.sortOrder === 'desc' ? 'asc' : 'desc'"
    >
      {{ filters.sortOrder === 'desc' ? '降序' : '升序' }}
    </UiButton>
    <span class="logs-count text-xs text-muted-foreground" role="status"
      >共 {{ loading && !hasRows ? '…' : formatNumber(totalLogs) }} 次</span
    >
    <UiButton
      color="primary"
      variant="tonal"
      size="small"
      prepend-icon="mdi-refresh"
      :loading="loading"
      @click="emit('refresh')"
      >刷新</UiButton
    >
  </div>

  <details class="advanced-filters mb-2.5">
    <summary>
      更多筛选与自定义时间<span v-if="advancedSummary"> · {{ advancedSummary }}</span>
    </summary>
    <div class="advanced-filters__grid">
      <UiInput v-model="filters.dimensions.channel" label="渠道名称（精确）" density="compact" hide-details clearable />
      <UiInput v-model="filters.dimensions.model" label="映射目标（精确）" density="compact" hide-details clearable />
      <UiSelect
        v-model="filters.dimensions.errorType"
        :items="errorItems"
        label="错误类型"
        placeholder="全部错误"
        searchable
        creatable
        clearable
      />
      <UiInput v-model="filters.dimensions.upstream" label="上游地址" density="compact" hide-details clearable />
      <UiInput v-model="filters.dimensions.keyMask" label="密钥掩码" density="compact" hide-details clearable />
      <UiSelect v-model="filters.retriedFilter" :items="booleanFilterItems" label="是否重试" />
      <UiSelect v-model="filters.streamFilter" :items="booleanFilterItems" label="是否流式" />
      <UiInput
        v-if="filters.datePreset === 'custom'"
        v-model="filters.fromTime"
        type="datetime-local"
        label="开始时间"
        density="compact"
        hide-details
      />
      <UiInput
        v-if="filters.datePreset === 'custom'"
        v-model="filters.toTime"
        type="datetime-local"
        label="结束时间"
        density="compact"
        hide-details
      />
      <UiButton variant="text" color="primary" prepend-icon="mdi-filter-remove-outline" @click="emit('clear')"
        >清除全部筛选</UiButton
      >
    </div>
  </details>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { formatNumber } from '@/shared/utils/format'
import { errorLabel, errorOptions } from '@/shared/utils/requestErrors'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import { logProtocolOptions, logStatusItems } from '@/features/observability/utils/logFilters'
import type { DatePreset, RequestLogFilters } from '@/features/observability/composables/useRequestLogs'

const filters = defineModel<RequestLogFilters>({ required: true })
defineProps<{ loading: boolean; hasRows: boolean; totalLogs: number }>()
const emit = defineEmits<{ search: []; refresh: []; clear: [] }>()

const typeItems = logProtocolOptions('全部')
const errorItems = errorOptions()

const datePresetItems: Array<{ title: string; value: DatePreset }> = [
  { title: '今天', value: 'today' },
  { title: '昨天', value: 'yesterday' },
  { title: '全部', value: 'all' },
  { title: '自定义', value: 'custom' }
]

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

const advancedSummary = computed(() =>
  [
    filters.value.dimensions.channel && `渠道 ${filters.value.dimensions.channel}`,
    filters.value.dimensions.model && `映射目标 ${filters.value.dimensions.model}`,
    filters.value.dimensions.upstream && `上游 ${filters.value.dimensions.upstream}`,
    errorLabel(filters.value.dimensions.errorType),
    filters.value.dimensions.keyMask,
    filters.value.retriedFilter && (filters.value.retriedFilter === 'true' ? '已重试' : '未重试'),
    filters.value.streamFilter && (filters.value.streamFilter === 'true' ? '流式' : '非流式'),
    filters.value.datePreset === 'custom' && `${filters.value.fromTime || '不限'} 至 ${filters.value.toTime || '不限'}`
  ]
    .filter(Boolean)
    .join(' · ')
)
</script>

<style scoped>
@reference "@/styles/index.css";

.logs-actions {
  @apply flex shrink-0 items-end gap-2 flex-wrap justify-start px-3 py-2.5 bg-card border border-border rounded-card;
}
.date-preset-select,
.type-filter-select {
  @apply [flex:0_1_152px] min-w-32;
}
.logs-count {
  @apply [flex:1] whitespace-nowrap self-center;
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
@media (max-width: 600px) {
  .date-preset-select,
  .type-filter-select {
    @apply [flex:1_1_140px];
  }
}
</style>
