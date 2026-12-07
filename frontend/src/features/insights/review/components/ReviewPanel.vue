<template>
  <section class="space-y-4">
    <div class="flex flex-wrap items-center gap-3">
      <UiInput v-model="store.search" label="搜索会话" class="min-w-48 flex-1" @keyup.enter="store.load()" />
      <UiSelect v-model="store.filter" :items="filters" label="筛选" class="w-40" @update:model-value="store.load()" />
      <UiButton variant="tonal" :loading="store.loading" @click="store.load()">刷新列表</UiButton>
      <UiButton variant="outlined" @click="settingsOpen = true">复盘设置</UiButton>
    </div>
    <UiAlert v-if="store.extraction?.requestLogsEnabled === false && !store.extraction?.localHistoryEnabled" type="warning">
      请求日志已关闭，无法收录新会话。请在网关设置中开启请求日志。
    </UiAlert>
    <UiAlert v-else-if="store.extraction?.lastError" type="warning"><details><summary class="cursor-pointer">部分会话未能同步，点击查看原因</summary><pre class="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words text-xs">{{ store.extraction.lastError }}</pre></details></UiAlert>
    <UiAlert v-if="store.error || store.pollError || store.statusError || actionError" type="error">{{ actionError || store.error || store.pollError || store.statusError }}</UiAlert>
    <div class="grid items-start gap-4 lg:grid-cols-[280px_minmax(0,1fr)]">
      <aside class="overflow-hidden rounded-panel border border-border bg-card" aria-label="复盘会话列表">
        <p class="border-b border-border px-4 py-3 text-sm font-semibold">会话列表</p>
        <p v-if="!store.sessions.length" class="p-5 text-sm text-muted-foreground">
          {{ store.loading ? '正在加载…' : store.search || store.filter !== 'all' ? '没有符合条件的会话，请调整搜索或筛选条件。' : '暂无可复盘的会话。本机 Agent 历史会自动同步；远程会话需开启请求日志。' }}
        </p>
        <div class="max-h-[65vh] overflow-y-auto">
          <button
            v-for="session in store.sessions"
            :key="session.key"
            type="button"
            :aria-pressed="session.key === selected"
            class="block w-full border-b border-border p-4 text-left transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
            :class="session.key === selected ? 'bg-primary/10' : ''"
            @click="choose(session.key)"
          >
            <span class="line-clamp-2 text-sm font-medium">{{ session.title || '未命名会话' }}</span>
            <span class="mt-2 block text-xs text-muted-foreground">
              {{ session.models?.length ? session.models.join(' · ') : session.topModel || '模型未记录' }} · {{ session.userTurns }} 条输入
            </span>
            <span class="mt-1 block text-xs text-muted-foreground">
              {{ formatShortDateTime(session.lastAt) }} · {{ session.hasReport ? '已完成分析' : '未复盘' }}{{ session.incomplete ? ' · 记录不完整' : '' }}
            </span>
          </button>
        </div>
        <UiButton v-if="store.cursor" block variant="text" :loading="store.loading" @click="store.load(true)">加载更多</UiButton>
      </aside>
      <main class="min-w-0 space-y-4">
        <ReviewProfileCard :profile="store.profile" :disabled="acting" @generate="generateProfile" />
        <UiAlert v-if="store.detailError" type="error">{{ store.detailError }}</UiAlert>
        <p v-if="store.detailLoading" role="status" class="p-6 text-muted-foreground">正在读取会话…</p>
        <template v-else-if="store.detail">
          <header class="flex flex-wrap items-start justify-between gap-3 rounded-panel border border-border bg-card p-5">
            <div class="min-w-0 flex-1">
              <h2 class="break-words text-lg font-semibold">{{ store.detail.session.title || '未命名会话' }}</h2>
              <p class="mt-1 text-sm text-muted-foreground">
                {{ store.detail.session.models?.length ? store.detail.session.models.join(' · ') : store.detail.session.topModel || '模型未记录' }} · {{ store.detail.session.userTurns }} 条提问 · {{ store.detail.session.endedAt ? '已结束' : '进行中' }}
              </p>
            </div>
            <UiButton :disabled="store.detail.session.hasReport || !!activeTask || acting" :loading="acting" @click="queue">{{ store.detail.session.hasReport ? '已完成分析' : '开始复盘' }}</UiButton>
          </header>
          <UiAlert v-if="store.detail.session.incomplete" type="warning">
            记录不完整：{{ store.detail.session.incompleteReason }}。报告仅基于保留下来的内容。
          </UiAlert>
          <UiAlert v-if="store.detail.session.reportStale" type="warning">
            会话内容已更新，报告保留首次分析时的记录，不会重复分析。
          </UiAlert>
          <div v-if="latestTask" class="flex flex-wrap items-center gap-3 rounded-panel bg-muted p-3 text-sm" role="status">
            <span>{{ taskLabel(latestTask) }}<template v-if="latestTask.total"> · 已处理 {{ latestTask.done }} / {{ latestTask.total }} 段</template></span>
            <span v-if="latestTask.error" class="break-all text-destructive">{{ latestTask.error }}</span>
            <UiButton v-if="activeTask && !activeTask.cancelling" size="small" variant="text" :disabled="acting" @click="cancel">取消任务</UiButton>
          </div>
          <div class="flex gap-2" role="tablist" aria-label="复盘内容">
            <UiButton role="tab" :aria-selected="mode === 'report'" :variant="mode === 'report' ? 'tonal' : 'text'" @click="mode = 'report'">复盘报告</UiButton>
            <UiButton role="tab" :aria-selected="mode === 'inputs'" :variant="mode === 'inputs' ? 'tonal' : 'text'" @click="mode = 'inputs'">我的提问</UiButton>
          </div>
          <ReviewReportView v-if="mode === 'report'" :report="store.report" @jump="jump" />
          <ReviewInputsView v-else :turns="store.detail.turns" :show-filtered="filtered" @update:show-filtered="setFiltered" />
        </template>
        <p v-else class="rounded-panel border border-dashed border-border p-8 text-center text-muted-foreground">选择一段会话，复盘你的提问方式。</p>
      </main>
    </div>
    <InsightsSettingsDialog v-model="settingsOpen" scope="materials" @changed="store.loadStatus()" @cleared="cleared" />
  </section>
</template>
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { InsightsSettingsDialog } from '@/features/insights/settings'
import ReviewInputsView from '@/features/insights/review/components/ReviewInputsView.vue'
import ReviewProfileCard from '@/features/insights/review/components/ReviewProfileCard.vue'
import ReviewReportView from '@/features/insights/review/components/ReviewReportView.vue'
import { useInsightsReviewStore } from '@/features/insights/review/store'
import { insightsReview } from '@/features/insights/review/service'
import { insightTaskLabels } from '@/types/insights'
import type { ReviewTask } from '@/types/insights'
import { useAuthStore } from '@/shared/stores/auth'
import { useVisiblePolling } from '@/shared/composables/useVisiblePolling'
import { apiErrorText } from '@/shared/services/http'
import { formatShortDateTime } from '@/shared/utils/datetime'

const ACTIVE_POLL_MS = 2000
const IDLE_POLL_MS = 10000
const filters = [
  { title: '全部会话', value: 'all' },
  { title: '未复盘', value: 'unreviewed' },
  { title: '已复盘', value: 'reviewed' },
  { title: '记录不完整', value: 'incomplete' }
]

const store = useInsightsReviewStore()
const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const settingsOpen = ref(false)
const acting = ref(false)
const filtered = ref(false)
const actionError = ref('')
const mode = ref<'report' | 'inputs'>('report')

const selected = computed(() => typeof route.query.session === 'string' ? route.query.session : '')
const isActive = (task: ReviewTask) => task.status === 'pending' || task.status === 'running'
const activeTask = computed(() => store.tasks.find(task => task.sessionKey === selected.value && isActive(task)))
const latestTask = computed(() => activeTask.value || store.tasks.find(task => task.sessionKey === selected.value))
const taskLabel = (task: ReviewTask) => task.status === 'running' && task.cancelling ? '取消中' : insightTaskLabels[task.status]

watch(selected, key => {
  filtered.value = false
  actionError.value = ''
  void store.select(key)
}, { immediate: true })

useVisiblePolling(
  async () => { if (auth.isAuthenticated) await store.poll() },
  () => store.tasks.some(isActive) ? ACTIVE_POLL_MS : IDLE_POLL_MS,
  () => store.pause()
)
onMounted(() => {
  void store.load()
  void store.loadStatus()
})

function choose(key: string) {
  void router.replace({ query: { ...route.query, session: key } })
}
function setFiltered(value: boolean) {
  filtered.value = value
  void store.select(selected.value, value)
}
async function jump(turn: number) {
  mode.value = 'inputs'
  await nextTick()
  const element = document.getElementById(`insight-turn-${turn}`)
  element?.scrollIntoView({ block: 'center' })
  element?.focus({ preventScroll: true })
}
async function act(run: () => Promise<unknown>) {
  acting.value = true
  actionError.value = ''
  const generation = auth.generation
  try {
    await run()
    if (generation === auth.generation) await store.poll(true)
  } catch (err) {
    if (generation === auth.generation) actionError.value = apiErrorText(err)
  } finally {
    acting.value = false
  }
}
const queue = () => act(() => insightsReview.queue(selected.value))
function cancel() {
  const id = activeTask.value?.id
  if (id) return act(() => insightsReview.cancel(id))
}
const generateProfile = () => act(() => insightsReview.queueProfile())
function cleared() {
  store.reset()
  void store.load()
  void store.loadStatus()
  void store.poll()
  void router.replace({ query: { ...route.query, session: undefined } })
}
</script>
