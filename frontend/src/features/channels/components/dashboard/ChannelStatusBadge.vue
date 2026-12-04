<template>
  <div class="status-badge" :class="statusClass">
    <UiTooltip location="top" content-class="status-tooltip" :open-on-focus="false">
      <template #activator="{ props: tooltipProps }">
        <span v-if="interactive" class="inline-flex" v-bind="tooltipProps" @click.stop>
          <UiMenu :max-width="230">
            <template #activator="{ props: menuProps }">
              <button
                type="button"
                class="badge-content is-interactive"
                v-bind="menuProps"
                :aria-label="`${statusLabel}，点击切换渠道状态`"
              >
                <UiIcon :size="iconSize" class="status-icon">{{ statusIcon }}</UiIcon>
                <span v-if="showLabel" class="status-label">{{ statusLabel }}</span>
                <UiIcon :size="12" class="status-chevron">mdi-chevron-down</UiIcon>
              </button>
            </template>

            <UiList density="compact" class="w-48 max-w-full">
              <div class="border-b border-border px-3 py-1.5 text-[11px] font-medium text-muted-foreground">
                切换渠道状态
              </div>
              <UiListItem v-if="canResume" @click="emit('action', 'resume')">
                <template #prepend><UiIcon size="small" color="success">mdi-play-circle</UiIcon></template>
                <span class="block">恢复活跃（重置熔断）</span>
              </UiListItem>
              <UiListItem v-else @click="emit('action', 'suspend')">
                <template #prepend><UiIcon size="small" color="warning">mdi-pause-circle</UiIcon></template>
                <span class="block">暂停调度</span>
              </UiListItem>
              <UiListItem @click="emit('action', 'disable')">
                <template #prepend><UiIcon size="small">mdi-stop-circle</UiIcon></template>
                <span class="block">禁用（移至备用池）</span>
              </UiListItem>
              <UiListItem @click="emit('action', 'deprecate')">
                <template #prepend><UiIcon size="small">mdi-archive-clock-outline</UiIcon></template>
                <span class="block">弃用（移至弃用池）</span>
              </UiListItem>
            </UiList>
          </UiMenu>
        </span>
        <div v-else class="badge-content" v-bind="tooltipProps" :aria-label="statusLabel">
          <UiIcon :size="iconSize" class="status-icon">{{ statusIcon }}</UiIcon>
          <span v-if="showLabel" class="status-label">{{ statusLabel }}</span>
        </div>
      </template>
      <div class="tooltip-content">
        <div class="font-bold mb-1">{{ statusLabel }}</div>
        <template v-if="metrics">
          <div class="text-xs" style="line-height: 1.6;">
            <div>请求数: {{ metrics.requestCount }}</div>
            <div>成功率: {{ metrics.successRate === undefined ? '—' : metrics.successRate.toFixed(1) + '%' }}</div>
            <div>连续失败: {{ metrics.consecutiveFailures }}</div>
            <div v-if="metrics.circuitState && metrics.circuitState !== 'closed'">
              熔断状态: {{ metrics.circuitState === 'open' ? '熔断中' : '半开探测' }}
              <template v-if="metrics.circuitConsecutiveFailures">（连续失败 {{ metrics.circuitConsecutiveFailures }}）</template>
            </div>
            <div v-if="metrics.lastSuccessAt">最后成功: {{ formatTime(metrics.lastSuccessAt) }}</div>
            <div v-if="metrics.lastFailureAt">最后失败: {{ formatTime(metrics.lastFailureAt) }}</div>
          </div>
        </template>
        <div v-else class="text-xs text-muted-foreground">暂无指标数据</div>
        <div class="mt-1.5 border-t border-border/60 pt-1 text-[11px] text-muted-foreground">
          {{ interactive ? '点击可切换状态（暂停 / 禁用 / 弃用 / 恢复）' : '状态仅供查看' }}
        </div>
      </div>
    </UiTooltip>
  </div>
</template>

<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiList from '@/shared/ui/navigation/List.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'
import UiMenu from '@/shared/ui/overlay/Menu.vue'
import UiTooltip from '@/shared/ui/overlay/Tooltip.vue'
import { computed } from 'vue'
import type { ChannelStatus, ChannelMetrics } from '@/api'
import { formatDateTime } from '@/shared/utils/datetime'

export type StatusQuickAction = 'resume' | 'suspend' | 'disable' | 'deprecate'

const props = withDefaults(defineProps<{
  status: ChannelStatus | 'healthy' | 'error' | 'unknown'
  metrics?: ChannelMetrics
  showLabel?: boolean
  size?: 'small' | 'default' | 'large'
  interactive?: boolean
}>(), { showLabel: true, size: 'default', interactive: false })

const emit = defineEmits<{ action: [action: StatusQuickAction] }>()

const canResume = computed(() => {
  if (props.status === 'suspended' || props.status === 'disabled' || props.status === 'deprecated') return true
  const state = props.metrics?.circuitState
  return state === 'open' || state === 'half_open'
})

type StatusPresentation = { icon: string; label: string; class: string }
const STATUS_CONFIG: Record<string, StatusPresentation> = {
  active:     { icon: 'mdi-check-circle', label: '活跃', class: 'status-active' },
  healthy:    { icon: 'mdi-check-circle', label: '健康', class: 'status-active' },
  suspended:  { icon: 'mdi-pause-circle', label: '熔断', class: 'status-suspended' },
  disabled:   { icon: 'mdi-close-circle', label: '禁用', class: 'status-disabled' },
  deprecated: { icon: 'mdi-archive-clock-outline', label: '弃用', class: 'status-deprecated' },
  error:      { icon: 'mdi-alert-circle', label: '错误', class: 'status-error' },
  unknown:    { icon: 'mdi-help-circle', label: '未知', class: 'status-unknown' }
}

// 渠道级熔断器运行时态（dashboard API 的 circuitState）：覆盖 active 渠道的展示。
// open=熔断（红）、half_open=探测中（黄）；closed 不覆盖原状态。
const CIRCUIT_CONFIG: Record<string, StatusPresentation> = {
  open:      { icon: 'mdi-flash-alert', label: '熔断', class: 'status-circuit-open' },
  half_open: { icon: 'mdi-check-underline-circle', label: '探测中', class: 'status-circuit-half-open' }
}

const circuitConfig = computed(() => {
  if (props.status !== 'active' && props.status !== 'healthy') return null
  const state = props.metrics?.circuitState
  if (!state || state === 'closed') return null
  return CIRCUIT_CONFIG[state] ?? null
})

const statusConfig = computed(() => circuitConfig.value ?? STATUS_CONFIG[props.status] ?? STATUS_CONFIG.unknown)
const statusIcon = computed(() => statusConfig.value.icon)
const statusLabel = computed(() => statusConfig.value.label)
const statusClass = computed(() => statusConfig.value.class)

const iconSize = computed(() => {
  switch (props.size) {
    case 'small': return 14
    case 'large': return 22
    default: return 18
  }
})

const formatTime = (dateStr: string): string => {
  const date = new Date(dateStr)
  const now = new Date()
  const diff = now.getTime() - date.getTime()
  if (diff < 60000) return '刚刚'
  if (diff < 3600000) return `${Math.floor(diff / 60000)} 分钟前`
  if (diff < 86400000) return `${Math.floor(diff / 3600000)} 小时前`
  return formatDateTime(date)
}
</script>

<style scoped>
@reference "@/styles/index.css";

.status-badge { --status-color: var(--muted-foreground); @apply inline-flex items-center; }
.status-active { --status-color: var(--success); }
.status-suspended, .status-circuit-half-open { --status-color: var(--warning); }
.status-disabled, .status-error, .status-circuit-open { --status-color: var(--destructive); }
.badge-content { @apply inline-flex items-center gap-1 [padding:4px_8px] rounded-badge [border:1px_solid_color-mix(in_srgb,_var(--status-color)_22%,_transparent)] [background:color-mix(in_srgb,_var(--status-color)_8%,_transparent)] [color:var(--status-color)] [font-size:0.75rem] cursor-help whitespace-nowrap transition-[border-color,background-color]; }
.badge-content.is-interactive { @apply cursor-pointer; }
.badge-content.is-interactive:hover,
.badge-content.is-interactive:focus-visible {
  border-color: color-mix(in srgb, var(--status-color) 52%, transparent);
  background: color-mix(in srgb, var(--status-color) 16%, transparent);
}
.status-chevron { @apply opacity-70 -mr-0.5; }
.status-label { @apply [font-size:0.75rem] font-medium; }
.tooltip-content { @apply max-w-65; }
</style>
