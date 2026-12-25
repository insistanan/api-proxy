<template>
  <div class="key-trend-chart-container">
    <!-- Header -->
    <div class="chart-header flex items-center justify-between mb-3 flex-wrap gap-2">
      <div class="flex items-center gap-2">
        <UiToggleGroup v-model="selectedDuration" :disabled="isLoading">
          <UiButton value="1h" size="small">1h</UiButton>
          <UiButton value="6h" size="small">6h</UiButton>
          <UiButton value="24h" size="small">24h</UiButton>
          <UiButton value="today" size="small">今日</UiButton>
        </UiToggleGroup>
        <UiButton
          aria-label="刷新密钥趋势"
          icon
          size="small"
          variant="text"
          :loading="isLoading"
          :disabled="isLoading"
          @click="refreshData()"
        >
          <UiIcon>mdi-refresh</UiIcon>
        </UiButton>
      </div>
      <UiToggleGroup v-model="selectedView" :disabled="isLoading">
        <UiButton value="traffic" size="small"> <UiIcon size="14">mdi-chart-line</UiIcon>流量 </UiButton>
        <UiButton value="tokens" size="small"> <UiIcon size="14">mdi-chart-areaspline</UiIcon>Token I/O </UiButton>
        <UiButton v-if="isConversationProtocol(channelType)" value="cache" size="small">
          <UiIcon size="14">mdi-database</UiIcon>缓存
        </UiButton>
      </UiToggleGroup>
    </div>

    <p v-if="loadError" class="mb-2 text-sm text-destructive" role="status">
      {{ loadError }}{{ historyData ? ' · 保留上次数据' : '' }}
    </p>
    <p v-if="isLoading && hasData" class="text-xs text-muted-foreground" role="status">正在刷新，保留上次数据</p>
    <div v-if="isLoading && !hasData" class="flex justify-center items-center" style="height: 240px">
      <UiSpinner size="28" color="primary" width="3" />
    </div>

    <!-- Empty -->
    <div
      v-else-if="!loadError && !hasData"
      class="flex flex-col justify-center items-center text-muted-foreground"
      style="height: 240px"
    >
      <UiIcon size="44" class="mb-2 text-muted-foreground">mdi-chart-timeline-variant</UiIcon>
      <div class="text-xs">选定时间范围内没有 Key 使用记录</div>
    </div>

    <!-- Chart -->
    <div v-else-if="hasData" class="chart-area">
      <TrendChart type="area" :height="280" :options="chartOptions" :series="chartSeries" />
      <details class="mt-2 text-sm" @toggle="showData = ($event.target as HTMLDetailsElement).open">
        <summary>查看密钥趋势明细</summary>
        <div v-if="showData" class="max-h-64 overflow-auto" tabindex="0">
          <UiTable>
            <thead>
              <tr>
                <th>时段</th>
                <th>密钥与指标</th>
                <th>{{ selectedView === 'traffic' ? '请求次数' : 'Token' }}</th>
              </tr>
            </thead>
            <tbody v-for="(series, index) in chartSeries" :key="index">
              <tr v-for="point in series.data" :key="point.x">
                <td>{{ formatShortDateTime(point.x) }}</td>
                <td>{{ series.name }}</td>
                <td>{{ formatNumber(point.y) }}</td>
              </tr>
            </tbody>
          </UiTable>
        </div>
      </details>
    </div>
  </div>
</template>

<script setup lang="ts">
import UiTable from '@/shared/ui/data/Table.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiSpinner from '@/shared/ui/feedback/Spinner.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { ref, shallowRef, computed, watch, onMounted, onUnmounted } from 'vue'
import type { TrendOptions } from '@/shared/utils/trendChart'
import { channelApiByType } from '@/api/channels'
import type { ChannelKeyMetricsHistoryResponse } from '@/types'
import { isConversationProtocol, type ApiTab } from '@/types/channel'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'
import { useChartPreference } from '@/shared/composables/useChartPreference'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import { useChartColors } from '@/shared/theme'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { formatNumber } from '@/shared/utils/format'
import { TrendChart } from '@/shared/utils/lazyChart'
import {
  AGGREGATION_INTERVALS,
  dualTooltip,
  failureBands,
  formatChartValue,
  trafficTooltip,
  trendMetrics,
  type ViewMode
} from '@/features/channels/utils/keyTrendChart'

const props = defineProps<{
  channelId: number
  channelType: ApiTab
}>()

const chartColors = useChartColors()
const { showToast } = useToast()

const { selectedView, selectedDuration, loadPreferences } = useChartPreference<ViewMode>(
  'keyTrendChart',
  () => props.channelType,
  isConversationProtocol(props.channelType) ? ['traffic', 'tokens', 'cache'] : ['traffic', 'tokens'],
  { view: 'tokens', duration: '1h' }
)

const showData = ref(false)
const loadError = ref('')
const isLoading = ref(false)
const isRefreshing = ref(false)
const historyData = shallowRef<ChannelKeyMetricsHistoryResponse | null>(null)
let refreshRequestId = 0

const { start: startAutoRefresh, stop: stopAutoRefresh } = useAutoRefresh(() => refreshData(true), isRefreshing, 2000)

const keyColors = computed(() => chartColors.value.series)

const hasData = computed(() => {
  if (!historyData.value) return false
  return (
    historyData.value.keys &&
    historyData.value.keys.length > 0 &&
    historyData.value.keys.some(k => k.dataPoints && k.dataPoints.length > 0)
  )
})

const failureAnnotations = computed(() =>
  selectedView.value === 'traffic' && historyData.value
    ? failureBands(historyData.value, selectedDuration.value, chartColors.value.danger)
    : []
)

const getChartColors = (): string[] => {
  const keyCount = historyData.value?.keys?.length || 0
  if (keyCount === 0) return keyColors.value
  return historyData.value!.keys.flatMap((_, i) =>
    trendMetrics[selectedView.value].map(() => keyColors.value[i % keyColors.value.length])
  )
}

const buildTrafficTooltip = (timestamp: number): string => {
  const history = historyData.value
  if (!history?.keys) return ''
  return trafficTooltip(history, timestamp, selectedDuration.value, keyColors.value, chartColors.value.danger)
}

const buildDualTooltip = (timestamp: number): string => {
  const history = historyData.value
  if (!history?.keys || selectedView.value === 'traffic') return ''
  return dualTooltip(history, timestamp, selectedDuration.value, selectedView.value, keyColors.value, chartColors.value)
}

const chartOptions = computed<TrendOptions>(() => {
  const mode = selectedView.value
  return {
    theme: chartColors.value,
    colors: getChartColors(),
    smooth: true,
    interval: AGGREGATION_INTERVALS[selectedDuration.value],
    dual: mode !== 'traffic',
    bands: failureAnnotations.value,
    axisLabel: value => formatChartValue(value, mode),
    valueLabel: value => formatChartValue(value, mode, true),
    tooltip: mode === 'traffic' ? buildTrafficTooltip : buildDualTooltip,
    empty: '选定时间范围内没有 Key 使用记录'
  }
})

const chartSeries = computed(() => {
  const keys = historyData.value?.keys
  if (!keys) return []
  const metrics = trendMetrics[selectedView.value]
  return keys.flatMap(key =>
    metrics.map(({ label, value }) => ({
      name: label ? `${key.keyMask} ${label}` : key.keyMask,
      data: key.dataPoints.map(point => ({ x: new Date(point.timestamp).getTime(), y: value(point) }))
    }))
  )
})

const refreshData = async (isAutoRefresh = false) => {
  const requestId = ++refreshRequestId
  isRefreshing.value = true
  if (!isAutoRefresh) isLoading.value = true
  try {
    const newData = await channelApiByType(props.channelType).getChannelKeyMetricsHistory(
      props.channelId,
      selectedDuration.value
    )
    if (requestId !== refreshRequestId) return
    // series 的变化由包装组件更新图表，保留一个绘制入口。
    loadError.value = ''
    historyData.value = newData
  } catch (error) {
    if (requestId !== refreshRequestId) return
    loadError.value = apiErrorText(error, '获取密钥趋势失败')
    // 2 秒自动刷新失败时不弹 toast、不清空图表，避免断连期间持续刷屏；手动刷新才提示。
    if (!isAutoRefresh) {
      showToast(apiErrorText(error, '获取 Key 历史数据失败'), 'error')
      historyData.value = null
    }
  } finally {
    if (requestId === refreshRequestId) {
      isRefreshing.value = false
      if (!isAutoRefresh) isLoading.value = false
    }
  }
}

watch(
  selectedDuration,
  () => {
    refreshData()
  },
  { flush: 'sync' }
)
watch(
  () => props.channelType,
  () => {
    const oldDuration = selectedDuration.value
    const prefs = loadPreferences()
    historyData.value = null
    if (oldDuration === prefs.duration) refreshData()
  }
)

onMounted(() => {
  refreshData()
  startAutoRefresh()
})
onUnmounted(() => {
  ++refreshRequestId
  stopAutoRefresh()
})
defineExpose({ refreshData })
</script>

<style scoped>
@reference "@/styles/index.css";

.key-trend-chart-container {
  @apply [padding:16px_20px] [background:var(--surface)] [border-top:1px_solid_color-mix(in_srgb,_var(--outline)_15%,_transparent)];
}

.chart-header {
  @apply flex-wrap gap-2;
}

.chart-area {
  @apply mt-1;
}
</style>
