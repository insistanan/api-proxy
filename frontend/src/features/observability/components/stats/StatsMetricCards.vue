<template>
  <div class="metric-grid" :class="{ compact }">
    <article v-for="item in items" :key="item.label" class="metric-card" :style="{ '--metric-color': item.color }">
      <div class="metric-card__top">
        <span>{{ item.label }}</span>
        <UiIcon :icon="item.icon" size="18" aria-hidden="true" />
      </div>
      <div class="metric-card__value" :title="item.rawValue">{{ item.value }}</div>
      <div class="metric-card__detail">{{ item.detail }}</div>
      <div
        v-if="previous && item.comparison && !compact"
        class="metric-card__comparison"
        :class="comparisonClass(item)"
      >
        <UiIcon v-if="item.comparison.direction === 'up'" size="12" icon="mdi-arrow-up-bold" />
        <UiIcon v-else-if="item.comparison.direction === 'down'" size="12" icon="mdi-arrow-down-bold" />
        <span>{{ item.comparison.text }}</span>
      </div>
    </article>
  </div>
</template>

<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import { computed } from 'vue'
import type { RequestStatsSummary } from '@/types/metrics'
import {
  compareMetric,
  formatStatMs,
  formatStatNumber,
  formatStatPercent,
  type MetricComparison
} from '@/features/observability/utils/statsFormat'
import { chartColor } from '@/shared/theme'

const props = withDefaults(
  defineProps<{ summary?: RequestStatsSummary; previous?: RequestStatsSummary; compact?: boolean }>(),
  { compact: false }
)

interface MetricItem {
  label: string
  value: string
  rawValue: string
  detail: string
  icon: string
  color: string
  comparison?: MetricComparison
  better?: 'up' | 'down'
}

function comparisonClass(item: MetricItem) {
  const direction = item.comparison?.direction
  if (!item.better || !direction || direction === 'flat' || direction === 'unknown') return ''
  return direction === item.better ? 'is-good' : 'is-bad'
}

const items = computed<MetricItem[]>(() => {
  const summary = props.summary
  if (!summary) return []
  const all: MetricItem[] = [
    {
      label: '上游尝试',
      value: formatStatNumber(summary.totalRequests),
      rawValue: formatStatNumber(summary.totalRequests),
      detail: `${formatStatNumber(summary.totalCalls)} 个独立请求`,
      icon: 'mdi-chart-line',
      color: chartColor('indigo'),
      comparison: compareMetric(summary, props.previous, 'totalRequests')
    },
    {
      label: '成功率',
      value: formatStatPercent(summary.avgSuccessRate),
      rawValue: formatStatPercent(summary.avgSuccessRate),
      detail: `${formatStatNumber(summary.totalSuccess)} 成功 · ${formatStatNumber(summary.totalFailure)} 失败/中止`,
      icon: 'mdi-check-circle-outline',
      color: chartColor('jade'),
      comparison: compareMetric(summary, props.previous, 'avgSuccessRate', true),
      better: 'up'
    },
    {
      label: '总 Token',
      value: formatStatNumber(summary.totalInputTokens + summary.totalOutputTokens),
      rawValue: formatStatNumber(summary.totalInputTokens + summary.totalOutputTokens),
      detail: `输入总量 ${formatStatNumber(summary.totalInputTokens)} · 输出 ${formatStatNumber(summary.totalOutputTokens)}`,
      icon: 'mdi-database',
      color: chartColor('violet')
    },
    {
      label: '缓存命中率',
      value: formatStatPercent(summary.cacheHitRate),
      rawValue: formatStatPercent(summary.cacheHitRate),
      detail: `读取 ${formatStatNumber(summary.totalCacheReadTokens)} · 创建 ${formatStatNumber(summary.totalCacheCreationTokens)}`,
      icon: 'mdi-lightning-bolt',
      color: chartColor('copper'),
      comparison: compareMetric(summary, props.previous, 'cacheHitRate', true),
      better: 'up'
    },
    {
      label: 'P95 总耗时',
      value: formatStatMs(summary.p95DurationMs),
      rawValue: formatStatMs(summary.p95DurationMs),
      detail: `平均 ${formatStatMs(summary.avgDurationMs)} · P50 ${formatStatMs(summary.p50DurationMs)} · 最大 ${formatStatMs(summary.maxDurationMs)} · ${formatStatNumber(summary.durationSamples)} 个样本`,
      icon: 'mdi-timer-sand',
      color: chartColor('rose'),
      comparison: compareMetric(summary, props.previous, 'p95DurationMs'),
      better: 'down'
    },
    {
      label: 'P95 首字',
      value: formatStatMs(summary.p95FirstTokenMs),
      rawValue: formatStatMs(summary.p95FirstTokenMs),
      detail: `平均 ${formatStatMs(summary.avgFirstTokenMs)} · P50 ${formatStatMs(summary.p50FirstTokenMs)} · ${formatStatNumber(summary.firstTokenSamples)} 个样本`,
      icon: 'mdi-speedometer',
      color: chartColor('teal'),
      comparison: compareMetric(summary, props.previous, 'p95FirstTokenMs'),
      better: 'down'
    },
    {
      label: '平均输出速度',
      value: summary.avgTps > 0 ? `${formatStatNumber(summary.avgTps)} /s` : '--',
      rawValue: formatStatNumber(summary.avgTps),
      detail: 'Token/s · 有效尝试平均',
      icon: 'mdi-rocket-launch',
      color: chartColor('blue')
    },
    {
      label: '重试率',
      value: formatStatPercent(summary.retryRate),
      rawValue: formatStatPercent(summary.retryRate),
      detail: `${formatStatNumber(summary.totalRetried)} 次重试`,
      icon: 'mdi-sync',
      color: chartColor('coral'),
      comparison: compareMetric(summary, props.previous, 'retryRate', true),
      better: 'down'
    }
  ]
  return props.compact ? all.slice(0, 4) : all
})
</script>

<style scoped>
@reference "@/styles/index.css";

.metric-grid {
  @apply grid [grid-template-columns:repeat(4,_minmax(0,_1fr))] gap-3;
}
.metric-card {
  @apply relative min-w-0 [padding:16px_18px] overflow-hidden [border:1px_solid_color-mix(in_srgb,_var(--outline)_18%,_transparent)] rounded-card [background:color-mix(in_srgb,_var(--surface-bright)_50%,_transparent)];
}
.metric-card::before {
  @apply absolute [inset:0_auto_0_0] [width:3px] [background:var(--metric-color)] [content:''] opacity-90;
}
.metric-card__top {
  @apply flex items-center justify-between gap-2 text-muted-foreground [font-size:12px];
}
.metric-card__top .ui-icon {
  @apply [color:var(--metric-color)];
}
.metric-card__value {
  @apply mt-2.5 text-foreground [font-size:clamp(21px,_2vw,_28px)] font-bold [line-height:1.25] tabular-nums [overflow-wrap:anywhere];
}
.metric-card__detail {
  @apply min-h-4.5 mt-2 text-muted-foreground [font-size:12px] [line-height:1.7] [overflow-wrap:anywhere];
}
.metric-card__comparison {
  @apply flex items-center [gap:3px] mt-1.5 text-muted-foreground [font-size:11px];
}
.metric-card__comparison.is-good {
  @apply text-success;
}
.metric-card__comparison.is-bad {
  @apply text-destructive;
}
.metric-grid.compact {
  @apply [grid-template-columns:repeat(4,_minmax(0,_1fr))] gap-2;
}
.compact .metric-card {
  @apply [padding:10px_12px];
}
.compact .metric-card__value {
  @apply mt-1.5 [font-size:20px];
}
.compact .metric-card__detail {
  @apply mt-1;
}
@media (max-width: 1100px) {
  .metric-grid {
    @apply [grid-template-columns:repeat(2,_minmax(0,_1fr))];
  }
}
@media (max-width: 700px) {
  .metric-grid,
  .metric-grid.compact {
    @apply [grid-template-columns:repeat(2,_minmax(0,_1fr))];
  }
  .metric-card {
    @apply p-3;
  }
  .metric-card__value {
    @apply [font-size:20px];
  }
}
@media (max-width: 420px) {
  .metric-grid,
  .metric-grid.compact {
    @apply [grid-template-columns:1fr];
  }
}
</style>
