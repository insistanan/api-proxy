<template>
  <div class="conversation-timeline" :style="{ '--timeline-dock-height': `${dockHeight}px` }">
    <div ref="dock" class="timeline-dock" :class="{ 'timeline-dock--sticky': docked }">
      <slot name="heading" />
      <div class="timeline-actions">
        <UiButton
          v-if="shownCount < requests.length || logs.nextRequestCursor"
          size="small"
          variant="text"
          :loading="logs.roundsLoading"
          @click="loadEarlier"
          >加载更早的请求</UiButton
        >
        <UiButton v-if="logs.anchored" size="small" variant="tonal" @click="logs.loadRounds({ latest: true })"
          >回到最新请求</UiButton
        >
        <UiButton
          size="small"
          variant="text"
          prepend-icon="mdi-unfold-more-horizontal"
          :disabled="!rows.length"
          @click="expandAll"
          >展开当前调用</UiButton
        >
        <UiButton
          size="small"
          variant="text"
          prepend-icon="mdi-chevron-up"
          :disabled="!opened.size"
          @click="collapseAll"
          >全部收起</UiButton
        >
        <span class="timeline-scope" title="一轮对应一次已保留的网关调用；同一条用户消息可能触发多次调用"
          >显示 {{ visible.length }} 次调用</span
        >
      </div>
    </div>
    <slot name="overview" />
    <div v-if="!requests.length" class="p-4 text-muted-foreground">
      {{ logs.roundsLoading ? '正在加载调用…' : '此会话没有可用的请求记录。' }}
    </div>
    <details
      v-for="row in rows"
      :id="`log-round-${row.summary.requestId}`"
      :key="row.summary.requestId"
      class="timeline-round"
      :class="[`round-${row.status.color}`, { highlighted: row.summary.requestId === highlightRequestId }]"
      :open="opened.has(row.summary.requestId)"
      @toggle="toggleRound(row.summary, $event)"
    >
      <summary class="round-header">
        <span v-if="row.round" class="round-index">第 {{ row.round }} 轮</span>
        <span class="round-id" :title="row.summary.requestId"
          >{{ row.round ? '' : '调用 ' }}#{{ row.summary.requestId.slice(0, 8) }}</span
        >
        <span class="round-time">{{ formatDateTime(row.summary.startedAt || row.summary.unixMilli) }}</span>
        <UiBadge size="x-small" :color="row.status.color" variant="tonal">{{ row.status.label }}</UiBadge>
        <span class="round-meta tabular-nums" :title="row.active ? '自本次请求开始计时' : '本次请求的总耗时'">{{
          requestDuration(row.summary)
        }}</span>
        <span v-if="row.summary.model" class="round-meta">{{ row.summary.model }}</span>
        <span v-if="row.summary.channelName" class="round-meta">{{ row.summary.channelName }}</span>
        <span class="round-meta">{{ row.summary.stream ? 'stream' : 'normal' }}</span>
        <span class="round-spacer"></span>
        <UiIcon class="round-chevron" icon="mdi-chevron-down" size="small" />
        <span v-if="row.summary.promptPreview" class="round-prompt" :title="row.summary.promptPreview">
          <span class="text-muted-foreground">输入摘要：</span>{{ row.summary.promptPreview }}
        </span>
      </summary>
      <div v-if="opened.has(row.summary.requestId)" class="round-content">
        <div class="round-actions">
          <UiButton
            size="small"
            variant="text"
            prepend-icon="mdi-text-box-search-outline"
            @click="emit('inspect', row.summary.requestId)"
            >流量详情</UiButton
          >
        </div>
        <UiAlert v-if="logs.detailErrors[row.summary.requestId]" type="error">{{
          logs.detailErrors[row.summary.requestId]
        }}</UiAlert>
        <UiButton
          v-if="!row.detail || logs.detailErrors[row.summary.requestId]"
          size="small"
          variant="text"
          @click="loadOpened"
          >加载本轮内容</UiButton
        >
        <template v-if="row.detail">
          <ContextSnapshotPanel v-if="row.context && row.input" :snapshot="row.context" :body="row.input.body || ''" />
          <ToolTraceLinks v-if="row.detail.toolLinks" :links="row.detail.toolLinks" @locate="emit('inspect', $event)" />
          <div v-if="row.delta" class="delta-notice">{{ row.delta.notice }}</div>
          <details v-if="row.delta?.top" class="round-config">
            <summary>请求配置</summary>
            <span v-if="row.delta.removedTopFields.length" class="text-xs"
              >已移除：{{ row.delta.removedTopFields.join('、') }}</span
            >
            <JsonBodyPane :body="row.delta.top" title="本次请求配置" :meta="row.summary.requestId" wrap />
          </details>
          <div v-if="row.delta && !row.delta.repeated" class="trace-section">
            <div class="section-label">本次新增输入</div>
            <SessionInspector :body="row.delta.body" :replayable="false" compact history-input wrap />
          </div>
          <div v-else-if="!row.delta" class="text-xs text-muted-foreground">本次没有输入正文记录。</div>
          <div v-if="row.output" class="trace-section">
            <div class="section-label">模型回复</div>
            <SessionInspector :body="row.output.body || ''" :replayable="false" compact wrap />
          </div>
          <div v-else class="text-xs text-muted-foreground mt-3">
            {{ row.active ? '等待响应结束…' : '本次没有响应正文记录。' }}
          </div>
          <details v-if="row.attempts.length > 1" class="round-config">
            <summary>上游记录（{{ row.attempts.length }}）</summary>
            <div
              v-for="(attempt, index) in row.attempts"
              :key="attempt.attemptId ?? index"
              class="text-xs attempt-summary"
            >
              {{ attempt.label }} · {{ attempt.response?.statusCode || attempt.headers?.statusCode || '未收到响应' }}
              <span v-if="attempt.error" class="text-destructive">{{ attempt.error.body }}</span>
            </div>
          </details>
          <UiAlert v-if="row.detail.summary.errorMessage" class="mt-3" type="warning">{{
            row.detail.summary.errorMessage
          }}</UiAlert>
        </template>
      </div>
    </details>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiIcon from '@/shared/ui/icon/Icon.vue'
// 轮次摘要可分页；仅展开轮次和它的前一轮需要正文，增量始终来自实际请求。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { conversationVersion, summaryVersion } from '@/features/observability/utils/logSummary'
import { useLogSession } from '@/features/observability/composables/useLogSession'
import type { SystemLogSummary } from '@/types/logs'
import {
  getRequestDelta,
  logStatus,
  requestInputLog,
  traceContent
} from '@/features/observability/utils/logConversation'
import JsonBodyPane from '@/features/observability/components/common/JsonBodyPane.vue'
import SessionInspector from '@/features/observability/components/conversation/SessionInspector.vue'
import ContextSnapshotPanel from '@/features/observability/components/context/ContextSnapshotPanel.vue'
import ToolTraceLinks from '@/features/observability/components/conversation/ToolTraceLinks.vue'
import { formatDateTime } from '@/shared/utils/datetime'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'

const props = defineProps<{
  groupKey: string
  requests: SystemLogSummary[]
  highlightRequestId?: string
  docked?: boolean
}>()
const emit = defineEmits<{ inspect: [requestId: string] }>()
const logs = useLogSession()
const shownCount = ref(3)
const opened = ref(new Set<string>())
const now = ref(Date.now())
const dock = ref<HTMLElement | null>(null)
const dockHeight = ref(0)
let dockObserver: ResizeObserver | undefined
let generation = 0
let loadedGroupKey = ''
let latestRequestId = ''
const requestIndexes = computed(() => {
  const indexes = new Map<string, number>()
  props.requests.forEach(({ requestId }, index) => {
    if (!indexes.has(requestId)) indexes.set(requestId, index)
  })
  return indexes
})
const visible = computed(() => props.requests.slice(-shownCount.value))
const rows = computed(() =>
  visible.value.map(summary => {
    const detail = logs.details[summary.requestId]
    // 已结束的摘要优先，避免折叠卡片的旧详情让计时继续增长。
    const detailEnded =
      detail && ['completed', 'cancelled', 'failed', 'blocked', 'interrupted'].includes(detail.summary.status || '')
    const current = isRequestActive(summary) && detail && detailEnded ? detail.summary : summary
    const index = requestIndexes.value.get(summary.requestId)!
    const previous = index > 0 ? logs.details[props.requests[index - 1]!.requestId] : undefined
    const { input, attempts, output } = traceContent(detail?.trafficLogs || [])
    return {
      summary: current,
      round: summary.conversationRound,
      active: isRequestActive(current),
      detail,
      input,
      context: detail?.contexts?.find(
        snapshot => snapshot.phase === 'client_input' || snapshot.phase === 'client_request'
      ),
      attempts,
      output,
      delta:
        opened.value.has(summary.requestId) && input
          ? getRequestDelta(previous ? requestInputLog(previous.trafficLogs) : undefined, input)
          : undefined,
      status: logStatus(current)
    }
  })
)

function isRequestActive(summary: SystemLogSummary) {
  return !summary.endedAt && ['processing', 'retrying'].includes(summary.status || '')
}

function requestDuration(summary: SystemLogSummary): string {
  const active = isRequestActive(summary)
  const startedAt = summary.startedAt
  const duration = active
    ? startedAt
      ? now.value - startedAt
      : undefined
    : (summary.durationMs ?? (startedAt && summary.endedAt ? summary.endedAt - startedAt : undefined))
  if (duration === undefined || !Number.isFinite(duration) || duration < 0) return '耗时未知'
  const seconds = Math.floor(duration / 1000)
  const minutes = Math.floor(seconds / 60)
  const elapsed =
    seconds < 60
      ? `${seconds}秒`
      : minutes < 60
        ? `${minutes}分${seconds % 60}秒`
        : `${Math.floor(minutes / 60)}小时${minutes % 60}分${seconds % 60}秒`
  return `${active ? '已运行' : '耗时'} ${elapsed}`
}

const { start: startClock } = useAutoRefresh(
  () => {
    now.value = Date.now()
  },
  computed(() => !rows.value.some(row => row.active)),
  1000
)
onMounted(startClock)
onMounted(() => {
  if (!props.docked || !dock.value) return
  // 吸顶栏在收拢、换行和字体变化时都会变高，调用标题跟随真实高度避让。
  dockObserver = new ResizeObserver(([entry]) => {
    if (entry) dockHeight.value = entry.target.getBoundingClientRect().height
  })
  dockHeight.value = dock.value.getBoundingClientRect().height
  dockObserver.observe(dock.value)
})

async function loadOpened() {
  const revision = ++generation
  const needed = new Map<string, SystemLogSummary>()
  props.requests.forEach((summary, index) => {
    if (!opened.value.has(summary.requestId)) return
    needed.set(summary.requestId, summary)
    if (index > 0) needed.set(props.requests[index - 1]!.requestId, props.requests[index - 1]!)
  })
  const pending = Array.from(needed.values())
  for (let offset = 0; offset < pending.length; offset += 3) {
    if (revision !== generation) return
    // 错误已写入 store 的逐轮错误状态；一轮失败不阻断其他轮次。
    await Promise.allSettled(
      pending.slice(offset, offset + 3).map(summary => logs.loadDetail(summary.requestId, summary))
    )
  }
}
function toggleRound(summary: SystemLogSummary, event: Event) {
  const expanded = (event.target as HTMLElement).hasAttribute('open')
  if (opened.value.has(summary.requestId) === expanded) return
  const next = new Set(opened.value)
  if (expanded) next.add(summary.requestId)
  else next.delete(summary.requestId)
  opened.value = next
  if (expanded) void loadOpened()
}
function expandAll() {
  opened.value = new Set(visible.value.map(summary => summary.requestId))
  void loadOpened()
}
function collapseAll() {
  opened.value = new Set()
}
async function loadEarlier() {
  if (shownCount.value >= props.requests.length && logs.nextRequestCursor) await logs.loadRounds({ more: true })
  shownCount.value += 3
}
async function revealHighlight() {
  const id = props.highlightRequestId
  if (id === undefined) return
  const index = requestIndexes.value.get(id)
  if (index === undefined) return
  shownCount.value = Math.max(shownCount.value, props.requests.length - index)
  opened.value = new Set([...opened.value, id])
  await loadOpened()
  await nextTick()
  document.getElementById(`log-round-${props.highlightRequestId}`)?.scrollIntoView({ block: 'nearest' })
}
watch(
  () =>
    `${props.groupKey}:${conversationVersion(logs.selectedConversation)}:${props.requests.map(summary => `${summary.requestId}:${summaryVersion(summary)}`).join(',')}`,
  () => {
    now.value = Date.now()
    const changed = loadedGroupKey !== props.groupKey
    if (changed) {
      generation++
      shownCount.value = 3
      opened.value = new Set()
      loadedGroupKey = props.groupKey
      latestRequestId = ''
    }
    const latest = props.requests[props.requests.length - 1]
    if (latest && latest.requestId !== latestRequestId) {
      const next = new Set(opened.value)
      next.delete(latestRequestId)
      next.add(latest.requestId)
      opened.value = next
      latestRequestId = latest.requestId
    }
    void loadOpened()
    void revealHighlight()
  },
  { immediate: true }
)
watch(
  () => props.highlightRequestId,
  () => {
    void revealHighlight()
  }
)
onBeforeUnmount(() => {
  generation++
  dockObserver?.disconnect()
})
</script>

<style scoped>
@reference "@/styles/index.css";

.timeline-dock {
  @apply mb-3;
}
.timeline-dock--sticky {
  @apply sticky top-0 z-10 border-b border-border [background:var(--surface)] px-3 rounded-t-control;
  overflow-anchor: none;
}
.timeline-actions {
  @apply flex items-center gap-1 flex-wrap py-2;
}
.timeline-scope {
  @apply ml-auto text-xs text-muted-foreground tabular-nums;
}
.timeline-round {
  @apply border border-border [border-left:3px_solid_var(--border)] rounded-control bg-card mb-3 [overflow-wrap:anywhere];
  scroll-margin-top: calc(var(--timeline-dock-height, 0px) + 12px);
}
.timeline-round.round-success {
  @apply [border-left-color:color-mix(in_srgb,_var(--success)_75%,_transparent)];
}
.timeline-round.round-warning {
  @apply [border-left-color:color-mix(in_srgb,_var(--warning)_75%,_transparent)];
}
.timeline-round.round-error {
  @apply [border-left-color:color-mix(in_srgb,_var(--destructive)_80%,_transparent)];
}
.timeline-round.round-info {
  @apply [border-left-color:color-mix(in_srgb,_var(--info)_75%,_transparent)];
}
.timeline-round.round-secondary {
  @apply [border-left-color:color-mix(in_srgb,_var(--secondary)_60%,_transparent)];
}
.timeline-round.highlighted {
  @apply border-primary [box-shadow:0_0_0_1px_var(--primary)];
}
.round-header {
  @apply sticky [top:var(--timeline-dock-height,_0px)] [z-index:2] flex items-center gap-2 flex-wrap [padding:10px_14px] cursor-pointer [background:var(--surface)] border-b border-border rounded-t-control [list-style:none] text-[13px];
}
.round-header::-webkit-details-marker {
  @apply hidden;
}
.timeline-round:not([open]) .round-header {
  @apply [border-bottom-color:transparent];
}
.round-header:focus-visible {
  @apply [outline:2px_solid_var(--primary)] [outline-offset:-2px];
}
.round-index {
  @apply text-[11px] font-semibold tabular-nums px-2 py-1 rounded-badge bg-primary/8 text-primary whitespace-nowrap;
}
.round-id {
  @apply text-[11px] font-mono text-muted-foreground whitespace-nowrap;
}
.round-time {
  @apply [font-size:13px] [color:color-mix(in_srgb,_var(--foreground)_75%,_transparent)] whitespace-nowrap;
}
.round-meta {
  @apply [font-size:12px] [color:color-mix(in_srgb,_var(--foreground)_55%,_transparent)];
}
.round-prompt {
  @apply basis-full min-w-0 truncate text-sm text-foreground;
}
.round-spacer {
  @apply [flex:1_1_auto];
}
.round-chevron {
  @apply text-primary [transition:transform_0.15s_ease];
}
.timeline-round[open] .round-chevron {
  @apply [transform:rotate(180deg)];
}
.round-content {
  @apply [padding:4px_16px_16px];
}
.round-actions {
  @apply flex justify-end;
}
.delta-notice {
  @apply [font-size:13px] [color:color-mix(in_srgb,_var(--foreground)_75%,_transparent)] [margin:8px_0_12px] [padding:6px_10px] rounded-badge [background:color-mix(in_srgb,_var(--surface-variant)_35%,_transparent)];
}
.round-config {
  @apply [margin:12px_0];
}
.round-config > summary {
  @apply cursor-pointer [padding:8px_0] [font-size:13px];
}
.trace-section {
  @apply mt-1;
}
.section-label {
  @apply [font-size:12px] font-semibold [letter-spacing:0.02em] [color:color-mix(in_srgb,_var(--foreground)_55%,_transparent)] [margin:16px_0_8px];
}
.attempt-summary {
  @apply [padding:6px_0];
}
@media (prefers-reduced-motion: reduce) {
  .round-chevron {
    @apply transition-none;
  }
}
</style>
