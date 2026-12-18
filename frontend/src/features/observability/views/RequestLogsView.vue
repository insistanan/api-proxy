<template>
  <div class="request-logs-view" :class="{ 'system-tab-active': activeTab === 'system' }">
    <div class="logs-page-header">
      <PageHeader title="请求与会话观测" description="查看上游尝试、会话轨迹，以及模型每次调用的上下文与变化。">
        <template v-if="activeTab === 'request'">
          <UiButton
            variant="outlined"
            size="small"
            prepend-icon="mdi-download"
            :disabled="!requestLogs.length"
            @click="exportRequestLogs(requestLogs, page)"
            >导出本页</UiButton
          >
          <span class="mx-0.5 h-5 w-px bg-border/80" aria-hidden="true"></span>
          <UiButton color="error" variant="tonal" size="small" prepend-icon="mdi-broom" @click="purgeDialog = true"
            >清理日志</UiButton
          >
        </template>
      </PageHeader>
      <div class="logs-toolbar">
        <UiTabs v-model="activeTab" class="logs-tabs" aria-label="日志视图">
          <UiButton role="tab" variant="text" value="request">模型调用</UiButton>
          <UiButton role="tab" variant="text" value="stats">统计概览</UiButton>
          <UiButton role="tab" variant="text" value="system">会话轨迹</UiButton>
          <UiButton role="tab" variant="text" value="review">对话复盘</UiButton>
          <UiButton role="tab" variant="text" value="runtime">运行日志</UiButton>
        </UiTabs>
      </div>
      <LogStorageStatus class="logs-storage" />
    </div>

    <div v-show="activeTab === 'request'" class="request-tab-panel">
      <UiButton v-if="drilled" variant="text" size="small" class="self-start" @click="activeTab = 'stats'"
        >返回统计概览</UiButton
      >
      <RequestLogToolbar
        v-model="query.filters"
        :loading="loading"
        :has-rows="!!requestLogs.length"
        :total-logs="totalLogs"
        @refresh="loadLogs"
        @clear="query.clearFilters"
        @search="query.resetAndLoad"
      />
      <UiAlert v-if="purgeNotice" type="success" class="mb-4" closable @click:close="purgeNotice = ''">
        {{ purgeNotice }}
      </UiAlert>
      <UiAlert v-if="logsStore.compactionError" type="warning" class="mb-4">
        日志已删除，空间回收未完成：{{ logsStore.compactionError }}
        <UiButton variant="text" :loading="logsStore.purging" @click="logsStore.retryCompaction">仅重试压缩</UiButton>
      </UiAlert>

      <UiAlert v-if="error" type="error" class="mb-4">
        {{ error }}
        <span v-if="requestLogs.length">；下方保留上次成功加载的结果。</span>
      </UiAlert>

      <RequestLogTable
        v-model:page="page"
        v-model:page-size="pageSize"
        :loading="loading"
        :request-logs="requestLogs"
        :total-logs="totalLogs"
        :total-pages="totalPages"
        @failure="selectedFailure = $event"
        @inspect="callDetailId = $event"
        @locate="openSystemLog"
      />
    </div>

    <div v-show="activeTab === 'stats'" class="stats-tab-panel">
      <RequestStatsPanel v-if="statsVisited" :paused="activeTab !== 'stats'" show-protocol @drill="applyStatsDrill" />
    </div>

    <RequestFailureDialog v-model="selectedFailure" @locate="openSystemLog" />
    <RequestLogDialog v-model="callDetailId" :source-version="callDetailVersion" @locate="locateFromDetail" />

    <SystemLogsPanel
      v-if="activeTab === 'system'"
      :request-id="systemRequestId"
      :highlight-request-id="highlightRequestId"
      @select="openSystemLog"
      @back="backToRequestTab"
    />
    <RuntimeLogsPanel v-if="runtimeVisited" v-show="activeTab === 'runtime'" />
    <ReviewPanel v-if="activeTab === 'review'" class="min-h-0 flex-1 overflow-y-auto" />

    <LogPurgeDialog v-model="purgeDialog" @purged="onPurged" />
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import UiTabs from '@/shared/ui/navigation/Tabs.vue'
import { computed, ref, shallowRef, watch } from 'vue'
import PageHeader from '@/shared/components/layout/PageHeader.vue'
import LogStorageStatus from '@/features/observability/components/log-panels/LogStorageStatus.vue'
import { useRoute, useRouter } from 'vue-router'
import RequestFailureDialog from '@/features/observability/components/log-panels/RequestFailureDialog.vue'
import SystemLogsPanel from '@/features/observability/components/log-panels/SystemLogsPanel.vue'
import RuntimeLogsPanel from '@/features/observability/components/log-panels/RuntimeLogsPanel.vue'
import { ReviewPanel } from '@/features/insights'
import RequestStatsPanel from '@/features/observability/components/stats/RequestStatsPanel.vue'
import { useLogsStore } from '@/features/observability/stores/logs'
import type { RequestLogEntry, RequestStatsDrill } from '@/types'
import { useRequestLogs } from '@/features/observability/composables/useRequestLogs'
import { exportRequestLogs } from '@/features/observability/utils/exportRequestLogs'
import RequestLogToolbar from '@/features/observability/components/log-panels/RequestLogToolbar.vue'
import RequestLogTable from '@/features/observability/components/log-panels/RequestLogTable.vue'
import RequestLogDialog from '@/features/observability/components/log-panels/RequestLogDialog.vue'
import LogPurgeDialog from '@/features/observability/components/log-panels/LogPurgeDialog.vue'
import { formatNumber } from '@/shared/utils/format'

type LogsTab = 'request' | 'stats' | 'system' | 'runtime' | 'review'
const route = useRoute()
const router = useRouter()
const logsStore = useLogsStore()
const activeTab = computed({
  get: (): LogsTab => {
    const tab = route.query.tab
    return tab === 'system' || tab === 'runtime' || tab === 'stats' || tab === 'review' ? tab : 'request'
  },
  set: (tab: LogsTab) => {
    const query = { ...route.query }
    if (tab !== 'review') delete query.session
    if (tab !== 'request') {
      query.tab = tab
      if (tab === 'runtime') delete query.id
    } else {
      delete query.tab
      delete query.id
    }
    router.replace({ query })
  }
})

const query = useRequestLogs(computed(() => activeTab.value === 'request'))
const { requestLogs, loading, error, totalLogs, totalPages, page, pageSize, loadLogs } = query

const callDetailId = ref('')
const callDetailVersion = computed(() => {
  const attempts = requestLogs.value.filter(item => item.requestId === callDetailId.value)
  return JSON.stringify(attempts)
})
const selectedFailure = shallowRef<RequestLogEntry | null>(null)

const highlightRequestId = ref('')

const purgeDialog = ref(false)
const systemRequestId = computed(() => String(route.query.id || ''))

const returnFailure = shallowRef<RequestLogEntry | null>(null)
let returnDetail = ''
const openSystemLog = (requestId: string) => {
  if (activeTab.value === 'request') {
    returnFailure.value = selectedFailure.value
    returnDetail = callDetailId.value
  }
  if (!requestId) return
  highlightRequestId.value = requestId
  router.replace({
    query: {
      ...route.query,
      tab: 'system',
      id: requestId
    }
  })
}

const backToRequestTab = () => {
  activeTab.value = 'request'
}
watch(activeTab, (tab, previous) => {
  if (previous !== 'system') return
  if (tab === 'request') {
    selectedFailure.value = returnFailure.value
    callDetailId.value = returnDetail
  }
  highlightRequestId.value = ''
  returnFailure.value = null
  returnDetail = ''
})

const locateFromDetail = (requestId: string) => {
  openSystemLog(requestId)
  callDetailId.value = ''
}
const statsVisited = ref(false)
const runtimeVisited = ref(false)
const drilled = ref(false)
watch(
  activeTab,
  tab => {
    if (tab === 'stats') {
      statsVisited.value = true
      drilled.value = false
    }
    if (tab === 'runtime') runtimeVisited.value = true
  },
  { immediate: true }
)

function applyStatsDrill(filters: RequestStatsDrill) {
  drilled.value = true
  query.applyStatsDrill(filters)
  activeTab.value = 'request'
}

async function onPurged(total: number) {
  callDetailId.value = ''
  await loadLogs()
  runtimeVisited.value = false
  statsVisited.value = false
  drilled.value = false
  purgeNotice.value = `清理完成，共删除 ${formatNumber(total)} 条日志记录`
}

const purgeNotice = ref('')
watch(purgeNotice, (value, _oldValue, onCleanup) => {
  if (!value) return
  const timer = window.setTimeout(() => {
    if (purgeNotice.value === value) purgeNotice.value = ''
  }, 6000)
  onCleanup(() => window.clearTimeout(timer))
})
</script>

<style scoped>
@reference "@/styles/index.css";

.request-logs-view {
  @apply flex flex-col gap-4;
  /* 视口高度减去顶栏与内容区上下内边距，表格在页面内滚动。 */
  @apply [height:calc(100dvh_-_var(--app-header-height)_-_var(--app-content-gap)_-_var(--app-content-gap))] min-h-0 overflow-hidden;
}

.logs-page-header {
  @apply grid [grid-template-columns:minmax(0,_1fr)_auto] items-center gap-x-6 gap-y-1 shrink-0 pb-3 border-b border-border;
}
.logs-page-header > :deep(.page-header) {
  @apply mb-0;
}
.logs-storage {
  @apply col-span-full min-w-0;
}
.logs-storage :deep(.storage-details) {
  @apply m-0;
}
.logs-storage :deep(summary) {
  @apply py-1;
}
.logs-storage :deep(.storage-details[open]) {
  @apply max-h-[25dvh] overflow-y-auto;
}

.logs-toolbar {
  @apply flex items-center justify-end min-w-0 p-0 shrink-0;
}

.logs-tabs {
  @apply [flex:0_0_auto];
}

.logs-tabs :deep([role='tab']) {
  @apply [font-size:13px] font-semibold [letter-spacing:0] min-w-22;
}

.system-tab-active > :deep(.system-logs-panel) {
  @apply [flex:1_1_auto] min-h-0;
}

.request-tab-panel {
  @apply [flex:1_1_auto] min-h-0 flex flex-col overflow-y-auto pr-0.5;
}

.stats-tab-panel {
  @apply [flex:1_1_auto] min-h-0 p-0.5 overflow-y-auto;
}
@media (max-width: 600px) {
  .request-logs-view {
    @apply min-h-120;
  }
}
@media (max-width: 900px) {
  .logs-page-header {
    @apply grid-cols-1 gap-y-2;
  }
  .logs-toolbar {
    @apply justify-start overflow-x-auto;
  }
  .logs-tabs {
    @apply w-full;
  }
  .logs-tabs :deep([role='tab']) {
    @apply min-w-0 flex-1;
  }
}
</style>
