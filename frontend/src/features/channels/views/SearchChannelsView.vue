<template>
  <div>
    <DraftGuard :dirty="dirty" :busy="saving || (loading && !!draft)" />
    <PageHeader v-if="!draft" title="搜索渠道" description="Search · 联网搜索与网页正文读取">
      <UiButton variant="outlined" prepend-icon="mdi-cog" to="/settings?section=search">联网搜索设置</UiButton>
      <UiButton prepend-icon="mdi-plus" color="primary" :disabled="!config || saving || reloadRequired" @click="edit()"
        >添加渠道</UiButton
      >
    </PageHeader>
    <PageHeader v-else :title="editing ? '编辑搜索渠道' : '添加搜索渠道'" :description="draft.id" />
    <UiAlert v-if="error" :type="reloadRequired ? 'warning' : 'error'" class="mb-4">
      {{ error }}
      <UiButton v-if="!config || reloadRequired" size="small" :loading="loading" @click="requestReload"
        >重新加载</UiButton
      >
    </UiAlert>
    <UiAlert v-if="!draft && activityError" type="warning" class="mb-4"> 活跃度刷新失败：{{ activityError }} </UiAlert>
    <p v-if="loading" role="status">正在读取搜索渠道…</p>
    <SearchChannelForm
      v-else-if="draft"
      v-model="draft"
      :saving="saving"
      :readonly="reloadRequired"
      @cancel="cancel"
      @submit="saveDraft"
    />
    <div v-else-if="config" class="space-y-3">
      <div v-if="channels.length" class="flex flex-wrap items-center gap-2 border-y border-border py-3">
        <UiInput
          v-model="query"
          class="max-w-96 grow"
          density="compact"
          clearable
          aria-label="搜索渠道"
          placeholder="名称、服务商、ID 或专业方向"
        />
        <UiToggleGroup v-model="operation" aria-label="按能力筛选">
          <UiButton size="small" value="all">全部</UiButton>
          <UiButton size="small" value="search">搜索</UiButton>
          <UiButton size="small" value="read">读取正文</UiButton>
        </UiToggleGroup>
        <span class="text-xs text-muted-foreground" role="status">{{ filtered.length }} / {{ channels.length }}</span>
      </div>
      <EmptyState v-else title="尚未添加搜索渠道" icon="mdi-magnify" description="添加可搜索网页或读取正文的服务商。" />
      <EmptyState v-if="channels.length && !filtered.length" title="没有匹配的渠道" icon="mdi-magnify-close">
        <UiButton
          variant="outlined"
          @click="
            () => {
              query = ''
              operation = 'all'
            }
          "
          >重置筛选</UiButton
        >
      </EmptyState>
      <div v-if="filtered.length" class="flex flex-col gap-2">
        <article
          v-for="channel in filtered"
          :key="channel.id"
          class="channel-row search-channel-row"
          :class="[
            !channel.enabled && 'is-disabled',
            isRunning(channel.id)
              ? 'has-live-traffic'
              : hasRecentCalls(channel.id) && `has-recent-${recentTone(channel.id)}`
          ]"
        >
          <div class="grid gap-3 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] md:items-center">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <h2 class="break-words font-semibold">{{ channel.name }}</h2>
                <UiBadge v-if="isRunning(channel.id)" size="x-small" color="success" variant="tonal">
                  调用中 · {{ activityOf(channel.id)?.running }}
                </UiBadge>
                <UiBadge
                  v-else-if="recentCount(channel.id) > 0"
                  size="x-small"
                  :color="recentTone(channel.id)"
                  variant="tonal"
                >
                  近期已调用
                </UiBadge>
              </div>
              <div class="mt-1 flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                <span>{{ searchProviders[channel.provider].title }} · </span>
                <code class="break-all">{{ channel.id }}</code>
                <UiButton
                  icon="mdi-content-copy"
                  variant="text"
                  size="x-small"
                  aria-label="复制渠道 ID"
                  title="复制渠道 ID"
                  @click="copyText(channel.id, '已复制渠道 ID')"
                />
              </div>
            </div>
            <div class="min-w-0 space-y-1 text-sm">
              <div class="flex flex-wrap items-center gap-2">
                <span
                  v-for="op in channel.capabilities"
                  :key="op"
                  class="text-xs font-medium"
                  :class="isDefault(channel.id, op) ? 'text-primary' : ''"
                >
                  {{ isDefault(channel.id, op) ? '默认' : '' }}{{ operationTitles[op] }}
                </span>
                <span class="text-xs text-muted-foreground">优先级 {{ channel.priority }}</span>
                <span v-if="channel.maxConcurrent > 0" class="text-xs tabular-nums text-muted-foreground">
                  并发 {{ activityOf(channel.id)?.running ?? '—' }} / {{ channel.maxConcurrent }}
                </span>
              </div>
              <p v-if="channel.tags.length" class="break-words text-xs text-muted-foreground">
                {{ channel.tags.join(' · ') }}
              </p>
            </div>
            <div class="flex items-center gap-2">
              <UiSwitch
                :label="channel.enabled ? '已启用' : '已停用'"
                :model-value="channel.enabled"
                :aria-label="'启用 ' + channel.name"
                :disabled="saving || reloadRequired"
                @update:model-value="replace({ ...channel, enabled: $event })"
              />
              <UiButton
                icon="mdi-test-tube"
                variant="text"
                :title="channel.enabled ? '快捷测试' : '启用后可测试'"
                :aria-label="'测试 ' + channel.name"
                :disabled="!channel.enabled || saving || reloadRequired"
                @click="testing = channel"
              />
              <UiButton
                icon="mdi-pencil"
                variant="text"
                title="编辑"
                :aria-label="'编辑 ' + channel.name"
                :disabled="saving || reloadRequired"
                @click="edit(channel)"
              />
              <UiButton
                icon="mdi-delete"
                color="error"
                variant="text"
                title="删除"
                :aria-label="'删除 ' + channel.name"
                :disabled="saving || reloadRequired"
                @click="remove(channel)"
              />
            </div>
          </div>

          <div v-if="activityOf(channel.id)" class="search-channel-telemetry">
            <ChannelMetricsCell :show-cache="false" :metrics="metricsOf(channel.id)" />
            <div class="search-channel-summary">
              <span>15 分钟 · {{ recentCount(channel.id) > 0 ? `${recentCount(channel.id)} 次请求` : '无请求' }}</span>
              <span v-if="activityOf(channel.id)?.avgDurationMs" class="text-muted-foreground">
                平均 {{ formatDuration(activityOf(channel.id)?.avgDurationMs) }}
              </span>
              <span
                v-if="activityOf(channel.id)?.lastUsedAt"
                class="text-muted-foreground"
                :title="`最近调用：${formatDateTimeOr(activityOf(channel.id)?.lastUsedAt)}`"
              >
                最近 {{ formatRelativeTime(activityOf(channel.id)!.lastUsedAt!, now) }}
              </span>
            </div>
            <div
              v-if="barsOf(channel.id).length"
              class="search-channel-activity"
              role="img"
              :aria-label="`${channel.name} 最近 15 分钟 ${recentCount(channel.id)} 次请求，失败 ${recentFailureCount(channel.id)} 次`"
            >
              <ChannelActivityChart class="search-channel-sparkline" :bars="barsOf(channel.id)" />
            </div>
          </div>
        </article>
      </div>
    </div>
    <ConfirmDialog v-bind="dialog" />
    <SearchTestDialog :channel="testing" @close="testing = null" @tested="refreshAfterTest" />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import type { ChannelMetrics } from '@/types/channel'
import type { ChannelRecentActivity } from '@/types/metrics'
import type { SearchOperation } from '@/types/search'
import { useClipboard } from '@/shared/composables/useClipboard'
import { formatDateTimeOr, formatRelativeTime } from '@/shared/utils/datetime'
import { formatDuration } from '@/shared/utils/format'
import DraftGuard from '@/shared/components/overlay/DraftGuard.vue'
import ConfirmDialog from '@/shared/components/overlay/ConfirmDialog.vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import UiSwitch from '@/shared/ui/check/Switch.vue'
import ChannelActivityChart from '@/features/channels/components/dashboard/ChannelActivityChart.vue'
import ChannelMetricsCell from '@/features/channels/components/dashboard/ChannelMetricsCell.vue'
import SearchChannelForm from '@/features/channels/components/SearchChannelForm.vue'
import SearchTestDialog from '@/features/channels/components/SearchTestDialog.vue'
import { useChannelActivity } from '@/features/channels/composables/useChannelActivity'
import { useSearchChannels } from '@/features/channels/composables/useSearchChannels'
import { operationTitles, searchProviders } from '@/features/channels/utils/searchProviders'

const {
  config,
  draft,
  testing,
  dirty,
  dialog,
  saving,
  loading,
  reloadRequired,
  error,
  load,
  requestReload,
  edit,
  cancel,
  replace,
  saveDraft,
  remove,
  activityMap,
  activityError,
  now,
  refreshAfterTest
} = useSearchChannels()
const { copyText } = useClipboard()
const channels = computed(() =>
  [...(config.value?.channels ?? [])].sort((a, b) => b.priority - a.priority || a.id.localeCompare(b.id))
)
const operation = ref<SearchOperation | 'all'>('all')
const query = ref<string | null>('')
const filtered = computed(() => {
  const term = query.value?.trim().toLowerCase()
  return channels.value.filter(
    item =>
      (operation.value === 'all' || item.capabilities.includes(operation.value)) &&
      (!term ||
        [item.name, item.id, searchProviders[item.provider].title, ...item.tags].join(' ').toLowerCase().includes(term))
  )
})
const editing = computed(() => channels.value.some(item => item.id === draft.value?.id))

const channelIndexById = computed(() => new Map(channels.value.map((item, index) => [item.id, index])))

const recentActivityList = computed<ChannelRecentActivity[]>(() =>
  channels.value.map((channel, index) => {
    const item = activityMap.value[channel.id]
    return {
      channelIndex: index,
      segments: (item?.segments ?? []).map(seg => ({ ...seg, inputTokens: 0, outputTokens: 0 })),
      rpm: item?.rpm ?? 0,
      tpm: 0
    }
  })
)
const { getActivityBars } = useChannelActivity(recentActivityList)

const metricsById = computed(() => {
  const result = new Map<string, ChannelMetrics>()
  for (const [index, channel] of channels.value.entries()) {
    const item = activityMap.value[channel.id]
    const w15 = item?.timeWindows?.['15m']
    const requestCount = w15?.requestCount ?? 0
    const successCount = w15?.successCount ?? 0
    const failureCount = w15?.failureCount ?? 0
    const successRate = w15?.successRate ?? 0
    result.set(channel.id, {
      channelIndex: index,
      requestCount,
      successCount,
      failureCount,
      successRate,
      errorRate: requestCount > 0 ? 100 - successRate : 0,
      consecutiveFailures: 0,
      latency: item?.avgDurationMs ?? 0,
      timeWindows: item?.timeWindows ?? {
        '15m': { requestCount: 0, successCount: 0, failureCount: 0, successRate: 0 },
        '1h': { requestCount: 0, successCount: 0, failureCount: 0, successRate: 0 },
        '6h': { requestCount: 0, successCount: 0, failureCount: 0, successRate: 0 },
        '24h': { requestCount: 0, successCount: 0, failureCount: 0, successRate: 0 }
      }
    })
  }
  return result
})

const activityOf = (id: string) => activityMap.value[id]
const metricsOf = (id: string) => metricsById.value.get(id)
const isRunning = (id: string) => (activityOf(id)?.running ?? 0) > 0
const recentCount = (id: string) => activityOf(id)?.timeWindows?.['15m']?.requestCount ?? 0
const recentFailureCount = (id: string) => activityOf(id)?.timeWindows?.['15m']?.failureCount ?? 0
const hasRecentCalls = (id: string) => recentCount(id) > 0
const recentTone = (id: string): 'success' | 'warning' | 'error' => {
  const rate = activityOf(id)?.timeWindows?.['15m']?.successRate ?? 0
  if (rate >= 80) return 'success'
  if (rate >= 40) return 'warning'
  return 'error'
}
const barsOf = (id: string) => {
  const index = channelIndexById.value.get(id)
  return index === undefined ? [] : getActivityBars(index)
}

function isDefault(id: string, operation: SearchOperation) {
  return id === (operation === 'search' ? config.value?.defaultSearchId : config.value?.defaultReadId)
}

onMounted(load)
</script>

<style scoped>
@reference "@/styles/index.css";

.search-channel-row {
  @apply px-4 py-3.5 flex flex-col gap-3 panel-surface border-s-3 border-s-transparent [transition:border-color_160ms_var(--ease-out),_background-color_160ms_var(--ease-out)];
}
.search-channel-row.has-recent-success {
  @apply border-s-success/65;
}
.search-channel-row.has-recent-warning {
  @apply border-s-warning/75;
}
.search-channel-row.has-recent-error {
  @apply border-s-destructive/75;
}
.search-channel-row.has-live-traffic {
  @apply border-s-success;
}
.search-channel-row.is-disabled {
  @apply opacity-75;
}
.search-channel-telemetry {
  @apply grid gap-3 pt-2 border-t border-border/60 text-xs tabular-nums md:grid-cols-[minmax(190px,_250px)_minmax(160px,_1fr)_minmax(170px,_260px)] md:items-center;
}
.search-channel-summary {
  @apply flex flex-wrap items-center gap-x-3 gap-y-1;
}
.search-channel-activity {
  @apply relative h-8 min-w-0 [border-bottom:1px_solid_color-mix(in_srgb,_var(--outline)_16%,_transparent)];
}
.search-channel-sparkline {
  @apply [position:static] block w-full h-full opacity-85;
}
</style>
