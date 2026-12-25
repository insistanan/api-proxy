<template>
  <div class="system-logs-panel">
    <div class="system-toolbar">
      <UiInput
        v-model="search"
        label="搜索历史会话、任务、模型、渠道或请求 ID"
        maxlength="200"
        prepend-inner-icon="mdi-magnify"
        hide-details
        density="compact"
        clearable
        class="search-field"
      />
      <UiSelect v-model="logs.typeFilter" :items="typeItems" label="协议" class="type-field" />
      <UiSelect v-model="logs.statusFilter" :items="statusItems" label="包含调用状态" class="type-field" />
      <UiSelect v-model="days" :items="dateItems" label="调用时间" class="type-field" />
      <UiButton variant="tonal" prepend-icon="mdi-refresh" :loading="logs.listLoading" @click="logs.refresh()"
        >刷新</UiButton
      >
    </div>
    <UiAlert v-if="logs.listError" type="error">{{ logs.listError }}</UiAlert>
    <UiAlert v-if="locateError" type="error"
      >{{ locateError }}
      <UiButton v-if="highlightRequestId" variant="text" @click="emit('back')">返回请求日志</UiButton>
    </UiAlert>
    <div class="system-layout">
      <LogConversationList />
      <Teleport :to="fullscreenHost || 'body'" :disabled="!fullscreen || !fullscreenHost">
        <main
          ref="detailScroller"
          class="system-detail"
          :class="{ 'is-compact': compactHeading, 'system-detail--fullscreen': fullscreen && fullscreenHost }"
          @scroll.passive="updateCompactHeading"
        >
          <EmptyState
            v-if="!logs.selectedKey"
            variant="inline"
            icon="mdi-format-list-bulleted"
            title="选择一个会话，查看每次请求的新增输入和回复。"
          />
          <template v-else>
            <UiAlert v-if="logs.roundsError" type="error">{{ logs.roundsError }}</UiAlert>
            <UiAlert v-if="!logs.selectedConversation?.latest.conversationId" type="info"
              >此请求没有可靠的会话标识，单独保留。</UiAlert
            >
            <ConversationLogTimeline
              :group-key="logs.selectedKey"
              :requests="logs.requests"
              :highlight-request-id="highlightRequestId || requestId"
              docked
              @inspect="inspectedRequestId = $event"
            >
              <template #heading>
                <div class="conversation-heading">
                  <div class="conversation-heading-copy">
                    <div class="conversation-title-row">
                      <strong
                        :title="logs.selectedConversation ? conversationTitle(logs.selectedConversation) : '会话轨迹'"
                        >{{
                          logs.selectedConversation ? conversationTitle(logs.selectedConversation) : '会话轨迹'
                        }}</strong
                      >
                      <UiBadge
                        v-if="logs.selectedConversation"
                        size="x-small"
                        :color="logStatus(logs.selectedConversation.latest).color"
                        variant="tonal"
                        >最近调用：{{ logStatus(logs.selectedConversation.latest).label }}</UiBadge
                      >
                    </div>
                    <div class="conversation-subtitle">
                      {{
                        clientLabel(
                          logs.selectedConversation?.latest.clientFamily || logs.selectedConversation?.latest.client
                        )
                      }}
                      · {{ entryLabel(logs.selectedConversation?.latest.apiType) }} ·
                      {{ logs.selectedConversation?.requestCount }} 次调用
                    </div>
                    <div class="conversation-identity">
                      <div>
                        {{
                          identityLabel(logs.selectedConversation?.latest.identitySource)
                        }}；调用完成不代表整个会话结束
                      </div>
                    </div>
                  </div>
                  <span :title="reviewUnavailable"
                    ><UiButton size="small" variant="tonal" :disabled="!reviewReady" @click="reviewConversation"
                      >复盘此会话</UiButton
                    ></span
                  >
                  <UiButton
                    v-if="compactHeading"
                    size="small"
                    variant="text"
                    prepend-icon="mdi-chevron-up"
                    @click="scrollToOverview"
                    >回到概览</UiButton
                  >
                  <UiButton
                    v-if="!fullscreen && highlightRequestId"
                    size="small"
                    variant="text"
                    prepend-icon="mdi-arrow-left"
                    @click="emit('back')"
                    >返回请求日志</UiButton
                  >
                </div>
              </template>
              <template #overview>
                <ContextTrend
                  :group-key="logs.selectedKey"
                  :version="conversationVersion(logs.selectedConversation)"
                  :fullscreen="fullscreen"
                  @locate="emit('select', $event)"
                >
                  <template #heading-actions>
                    <ConversationExportButton :group-key="logs.selectedKey" :disabled="!logs.requests.length" />
                    <UiButton
                      v-show="!fullscreen"
                      size="small"
                      variant="tonal"
                      prepend-icon="mdi-fullscreen"
                      @click="openFullscreen"
                      >全屏查看</UiButton
                    >
                  </template>
                </ContextTrend>
              </template>
            </ConversationLogTimeline>
          </template>
        </main>
      </Teleport>
    </div>
    <UiDialog v-model="fullscreen" fullscreen title="会话上下文与轨迹">
      <section class="system-fullscreen">
        <header class="system-fullscreen-header">
          <UiButton size="small" variant="tonal" prepend-icon="mdi-arrow-left" @click="fullscreen = false"
            >返回会话</UiButton
          >
          <h2>会话上下文与轨迹</h2>
        </header>
        <div ref="fullscreenHost" class="system-fullscreen-body"></div>
      </section>
    </UiDialog>
    <RequestLogDialog v-model="inspectedRequestId" @locate="locateRelated" />
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiBadge from '@/shared/ui/feedback/Badge.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiDialog from '@/shared/ui/overlay/Dialog.vue'
// 页面只编排选择、筛选和可见期间的刷新；日志状态由 store 统一持有。
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import ConversationLogTimeline from '@/features/observability/components/conversation/ConversationLogTimeline.vue'
import ConversationExportButton from '@/features/observability/components/conversation/ConversationExportButton.vue'
import LogConversationList from '@/features/observability/components/log-panels/LogConversationList.vue'
import RequestLogDialog from '@/features/observability/components/log-panels/RequestLogDialog.vue'
import { conversationTitle, clientLabel, entryLabel } from '@/features/observability/utils/conversationLabels'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ContextTrend from '@/features/observability/components/context/ContextTrend.vue'
import { conversationVersion } from '@/features/observability/utils/logSummary'
import { useLogsStore } from '@/features/observability/stores/logs'
import { logStatus } from '@/features/observability/utils/logConversation'
import { logProtocolOptions } from '@/features/observability/utils/logFilters'
import { useRouter } from 'vue-router'
import { insightsReview } from '@/features/insights'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'

const router = useRouter()
const auth = useAuthStore()
const reviewReady = ref(false),
  reviewUnavailable = ref('正在检查是否可复盘…')
function reviewConversation() {
  void router.push({ path: '/logs', query: { tab: 'review', session: logs.selectedKey } })
}

const props = defineProps<{ requestId?: string; highlightRequestId?: string }>()
const emit = defineEmits<{ select: [requestId: string]; back: [] }>()
const logs = useLogsStore()
watch(
  () => [logs.selectedKey, auth.generation] as const,
  async ([key], _previous, onCleanup) => {
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    reviewReady.value = false
    reviewUnavailable.value = '正在检查是否可复盘…'
    if (!key || !auth.isAuthenticated) return
    try {
      await insightsReview.hasSession(key, controller.signal)
      controller.signal.throwIfAborted()
      reviewReady.value = true
      reviewUnavailable.value = ''
    } catch (err) {
      if (!controller.signal.aborted)
        reviewUnavailable.value =
          err instanceof ApiError && err.status === 404
            ? '会话尚未同步，或属于不支持复盘的子代理会话'
            : apiErrorText(err)
    }
  },
  { immediate: true }
)
const search = ref(logs.searchFilter)
const days = ref(0)
const locateError = ref('')
const inspectedRequestId = ref('')
const detailScroller = ref<HTMLElement | null>(null)
const compactHeading = ref(false)
const fullscreen = ref(false)
const fullscreenHost = ref<HTMLElement | null>(null)
let fullscreenScrollTop = 0
let fullscreenTrigger: HTMLElement | null = null
let disposed = false
let locateRevision = 0
let timer: ReturnType<typeof setTimeout> | undefined

const typeItems = logProtocolOptions()
const statusItems = [
  { title: '全部状态', value: '' },
  { title: '有失败调用', value: 'failed' },
  { title: '有进行中调用', value: 'processing' },
  { title: '有重试调用', value: 'retrying' },
  { title: '有已完成调用', value: 'completed' },
  { title: '有取消调用', value: 'cancelled' },
  { title: '有中断调用', value: 'interrupted' },
  { title: '有拦截调用', value: 'blocked' }
]
const dateItems = [
  { title: '全部历史', value: 0 },
  { title: '最近 24 小时', value: 1 },
  { title: '最近 7 天', value: 7 }
]
const identityLabels: Record<string, string> = {
  conversation_header: '会话请求头',
  claude_code_session: 'Claude Code 会话',
  conversation_query: '会话查询参数',
  session_header: '会话请求头',
  thread_header: '线程请求头',
  codex_thread: 'Codex 线程',
  request_conversation: '请求会话字段',
  metadata_conversation: '元数据会话字段',
  previous_response: '前序响应引用',
  request_session: '请求会话字段',
  structured_user_session: '客户端用户会话字段'
}
const identityLabel = (source?: string) =>
  source ? `会话标识来源：${identityLabels[source] || source}` : '会话标识来源未记录'

function updateCompactHeading() {
  const top = detailScroller.value?.scrollTop || 0
  // 收拢和展开使用不同阈值，避免标题高度变化时在临界点反复切换。
  if (top > 56) compactHeading.value = true
  else if (top < 8) compactHeading.value = false
}
function scrollToOverview() {
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  detailScroller.value?.scrollTo({ top: 0, behavior: reducedMotion ? 'instant' : 'smooth' })
}
function openFullscreen(event: MouseEvent) {
  fullscreenTrigger = event.currentTarget instanceof HTMLElement ? event.currentTarget : null
  fullscreen.value = true
}
// 全屏只移动现有视图，保留趋势选择、展开的轮次和加载状态。
watch(
  fullscreen,
  () => {
    fullscreenScrollTop = detailScroller.value?.scrollTop ?? 0
  },
  { flush: 'sync' }
)
watch(
  () => (fullscreen.value ? fullscreenHost.value : null),
  () => {
    if (detailScroller.value) detailScroller.value.scrollTop = fullscreenScrollTop
    updateCompactHeading()
  },
  { flush: 'post' }
)
watch(
  fullscreen,
  async open => {
    if (open) return
    await nextTick()
    if (!fullscreen.value && fullscreenTrigger?.isConnected) fullscreenTrigger.focus({ preventScroll: true })
    if (!fullscreen.value) fullscreenTrigger = null
  },
  { flush: 'post' }
)
watch(
  () => logs.selectedKey,
  async () => {
    if (!logs.selectedKey) fullscreen.value = false
    compactHeading.value = false
    await nextTick()
    if (detailScroller.value) detailScroller.value.scrollTop = 0
  },
  { flush: 'post' }
)

async function locate(id?: string) {
  const revision = ++locateRevision
  locateError.value = ''
  if (!id) return
  try {
    await logs.locateRequest(id)
  } catch (error) {
    if (revision === locateRevision && !disposed) locateError.value = apiErrorText(error, '定位请求失败')
  }
}
function locateRelated(id: string) {
  inspectedRequestId.value = ''
  emit('select', id)
}
function scheduleRefresh() {
  if (disposed) return
  timer = setTimeout(
    async () => {
      try {
        if (!document.hidden && !logs.listLoading && !logs.roundsLoading) await logs.refresh()
      } finally {
        scheduleRefresh()
      }
    },
    logs.active ? 5000 : 15000
  )
}

const debouncedSearch = useDebouncedAction(() => logs.loadConversations(), 300)

watch(
  () => props.requestId,
  id => {
    void locate(id)
  }
)
watch(search, value => {
  logs.searchFilter = (value || '').trim()
  logs.reset()
  debouncedSearch.schedule()
})
watch([() => logs.typeFilter, () => logs.statusFilter, days], () => {
  debouncedSearch.cancel()
  logs.reset()
  logs.searchFilter = (search.value || '').trim()
  logs.fromFilter = days.value ? new Date(Date.now() - days.value * 86400000).toISOString() : ''
  logs.toFilter = ''
  void logs.loadConversations()
})
onMounted(async () => {
  await logs.loadConversations()
  if (!disposed) await locate(props.requestId)
  scheduleRefresh()
})
onBeforeUnmount(() => {
  disposed = true
  locateRevision++
  if (timer) clearTimeout(timer)
  logs.reset()
  logs.searchFilter = ''
  logs.statusFilter = ''
  logs.fromFilter = ''
  logs.toFilter = ''
})
</script>

<style scoped>
@reference "@/styles/index.css";

.system-logs-panel {
  @apply flex flex-col gap-3 h-full min-h-0;
}
.system-toolbar {
  display: grid;
  grid-template-columns: minmax(220px, 1fr) repeat(3, minmax(120px, 160px)) auto;
  align-items: end;
  gap: 12px;
}
.system-toolbar > .ui-button {
  min-height: 40px;
  margin-bottom: 0;
}
.search-field {
  min-width: 0;
}
.type-field {
  min-width: 0;
}
.system-layout {
  @apply grid [grid-template-columns:260px_minmax(0,_1fr)] gap-4 [flex:1] min-h-0;
}
.system-detail {
  @apply min-w-0 min-h-0 overflow-auto;
  scrollbar-gutter: stable;
}
.system-fullscreen {
  @apply flex h-full min-h-0 flex-col;
}
.system-fullscreen-header {
  @apply flex shrink-0 items-center gap-3 border-b border-border bg-background px-4 pb-2;
  padding-top: max(8px, env(safe-area-inset-top));
}
.system-fullscreen-header h2 {
  @apply min-w-0 m-0 text-sm font-semibold;
}
.system-fullscreen-body {
  @apply flex min-h-0 flex-1;
}
.system-detail--fullscreen {
  @apply w-full overscroll-contain px-3 sm:px-6;
  padding-bottom: env(safe-area-inset-bottom);
}
.conversation-heading {
  @apply flex items-center gap-2 py-3;
  transition: padding 220ms var(--ease-out);
}
.conversation-heading-copy {
  @apply flex-1 min-w-0;
}
.conversation-title-row {
  @apply flex items-center gap-2 min-w-0;
}
.conversation-title-row strong {
  @apply truncate text-base leading-6;
  transition: font-size 220ms var(--ease-out);
}
.conversation-subtitle {
  @apply text-xs text-muted-foreground mt-1;
}
.conversation-identity {
  @apply grid text-xs text-muted-foreground;
  grid-template-rows: 1fr;
  opacity: 1;
  transition:
    grid-template-rows 220ms var(--ease-out),
    opacity 180ms var(--ease-out);
}
.conversation-identity > div {
  @apply overflow-hidden min-h-0 pt-1;
  transition: padding 220ms var(--ease-out);
}
.is-compact .conversation-heading {
  @apply py-2;
}
.is-compact .conversation-title-row strong {
  @apply text-sm;
}
.is-compact .conversation-identity {
  grid-template-rows: 0fr;
  opacity: 0;
}
.is-compact .conversation-identity > div {
  @apply pt-0;
}
.is-compact :deep(.timeline-dock) {
  box-shadow: 0 8px 16px -12px color-mix(in srgb, var(--foreground) 35%, transparent);
}
@media (max-width: 1100px) {
  .system-toolbar {
    grid-template-columns: repeat(3, minmax(0, 1fr)) auto;
  }
  .system-toolbar > .search-field {
    grid-column: 1 / -1;
  }
}
@media (max-width: 850px) {
  .system-layout {
    @apply [grid-template-columns:210px_minmax(0,_1fr)] gap-3;
  }
}
@media (max-width: 700px) {
  .system-layout {
    @apply grid-cols-1 [grid-template-rows:120px_minmax(0,_1fr)] gap-2;
  }
  .conversation-heading {
    @apply flex-wrap;
  }
  .conversation-heading-copy {
    @apply basis-full;
  }
  .conversation-identity {
    @apply hidden;
  }
}
@media (max-width: 520px) {
  .system-toolbar {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .system-toolbar > .ui-button {
    justify-self: stretch;
  }
}
@media (prefers-reduced-motion: reduce) {
  .conversation-heading,
  .conversation-title-row strong,
  .conversation-identity,
  .conversation-identity > div {
    transition: none;
  }
}
</style>
