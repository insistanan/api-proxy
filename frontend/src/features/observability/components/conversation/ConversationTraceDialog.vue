<template>
  <AppDialog
    v-model="visible"
    v-model:fullscreen="fullscreen"
    :title="`${conversation.name || conversation.firstPrompt || '未命名对话'} · 上下文与轨迹`"
    size="xl"
  >
    <template #header-actions>
      <UiButton
        size="small"
        variant="tonal"
        :prepend-icon="fullscreen ? 'mdi-arrow-left' : 'mdi-fullscreen'"
        @click="fullscreen = !fullscreen"
        >{{ fullscreen ? '返回会话' : '全屏查看' }}</UiButton
      >
    </template>
    <div class="flex items-center flex-wrap gap-2 mb-4">
      <code class="trace-key">{{ groupKey }}</code>
      <span class="flex-1"></span>
      <ConversationExportButton :group-key="groupKey" :disabled="!logs.requests.length" />
      <UiButton variant="tonal" size="small" prepend-icon="mdi-refresh" :loading="logs.roundsLoading" @click="refresh"
        >刷新</UiButton
      >
    </div>
    <UiAlert v-if="logs.roundsError" type="error" class="mb-4">{{ logs.roundsError }}</UiAlert>
    <ContextTrend :group-key="groupKey" :version="String(version)" :fullscreen="fullscreen" @locate="locate" />
    <EmptyState
      v-if="!logs.roundsLoading && !logs.roundsError && !logs.requests.length"
      variant="inline"
      icon="mdi-history"
      title="暂无会话日志"
      description="该对话尚未保存日志，或日志已按保留策略清理。对话信息仍可正常查看和命名。"
    />
    <ConversationLogTimeline
      v-else
      :group-key="groupKey"
      :requests="logs.requests"
      :highlight-request-id="highlightRequestId"
      @inspect="inspect"
    />
    <RequestLogDialog v-model="inspectedRequestId" @locate="inspect" />
  </AppDialog>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ConversationEntry } from '@/types/conversation'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import EmptyState from '@/shared/components/feedback/EmptyState.vue'
import ContextTrend from '@/features/observability/components/context/ContextTrend.vue'
import ConversationExportButton from '@/features/observability/components/conversation/ConversationExportButton.vue'
import ConversationLogTimeline from '@/features/observability/components/conversation/ConversationLogTimeline.vue'
import RequestLogDialog from '@/features/observability/components/log-panels/RequestLogDialog.vue'
import { provideLogSession } from '@/features/observability/composables/useLogSession'
import { summaryVersion } from '@/features/observability/utils/logSummary'
import { useAutoRefresh } from '@/shared/composables/useAutoRefresh'

const visible = defineModel<boolean>({ required: true })
const props = defineProps<{ conversation: ConversationEntry }>()
const logs = provideLogSession()
const groupKey = computed(() => `${props.conversation.apiKind.toLowerCase()}:${props.conversation.id}`)
const version = ref(0)
const highlightRequestId = ref('')
const fullscreen = ref(false)
const inspectedRequestId = ref('')

async function refresh() {
  logs.selectedKey = groupKey.value
  await logs.loadRounds({ latest: true })
  version.value++
}
const { start: startAutoRefresh } = useAutoRefresh(
  async () => {
    // 定位历史时暂停刷新，普通刷新保留已加载的分页。
    await logs.loadRounds()
  },
  computed(() => !visible.value || !!inspectedRequestId.value || logs.roundsLoading || logs.anchored),
  3000
)
onMounted(startAutoRefresh)
async function locate(requestId: string) {
  logs.selectedKey = groupKey.value
  if (!logs.requests.some(request => request.requestId === requestId)) await logs.loadRounds({ anchor: requestId })
  highlightRequestId.value = requestId
}
function inspect(requestId: string) {
  if (!inspectedRequestId.value) highlightRequestId.value = requestId
  inspectedRequestId.value = requestId
}
watch(
  () => logs.requests,
  requests => {
    const latest = requests[requests.length - 1]
    logs.selectedConversation = latest ? { key: groupKey.value, latest, requestCount: requests.length } : null
  }
)
watch(
  () => logs.requests.map(summary => `${summary.requestId}:${summaryVersion(summary)}`).join(','),
  () => {
    version.value++
  }
)
watch(
  groupKey,
  () => {
    logs.reset()
    highlightRequestId.value = ''
    inspectedRequestId.value = ''
    fullscreen.value = false
    void refresh()
  },
  { immediate: true }
)
onBeforeUnmount(() => logs.reset())
</script>

<style scoped>
@reference "@/styles/index.css";

.trace-key {
  @apply [overflow-wrap:anywhere];
}
</style>
