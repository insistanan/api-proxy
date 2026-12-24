<template>
  <div class="space-y-4">
    <header class="page-sticky-header flex flex-wrap items-center justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold tracking-tight">对话</h1>
        <p class="mt-1 text-[13px] text-muted-foreground">网关请求与本机智能体会话</p>
      </div>
      <WorkspaceTabs id="conversations" v-model="tab" label="对话来源" :items="countedTabs" />
    </header>

    <template v-if="tab !== 'gateway' && !isReading">
      <form class="panel-surface flex flex-wrap items-center gap-2.5 p-3" @submit.prevent="searchLocal">
        <UiInput
          v-model="localQuery"
          aria-label="搜索全部本机会话"
          placeholder="跨 5 类本机智能体搜索标题、目录、摘要或会话 ID…"
          prepend-inner-icon="mdi-magnify"
          density="compact"
          hide-details
          clearable
          class="min-w-48 flex-1"
        />
        <UiButton type="submit" variant="tonal" size="small" color="primary" :loading="searching">搜索本机</UiButton>
        <span v-if="appliedQuery" class="text-xs text-muted-foreground" role="status">
          <span
            v-if="appliedQuery !== localQuery?.trim()"
            class="inline-block max-w-48 truncate align-bottom"
            :title="appliedQuery"
            >“{{ appliedQuery }}” ·
          </span>
          共 {{ totalMatches }} 个本机会话
          <template v-if="totalMatches && !counts[localAgent]"> · 当前来源没有匹配，可切换到有结果的标签页</template>
        </span>
      </form>
      <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
      <UiAlert v-for="source in otherSourceProblems" :key="source.agent + source.path" type="warning">
        {{ source.agent }}：{{ source.errors.join('；') }}
        {{ source.errorCount > source.errors.length ? `（共 ${source.errorCount} 项问题）` : '' }}
      </UiAlert>
    </template>

    <div id="conversations-panel" role="tabpanel" :aria-labelledby="`conversations-${tab}-tab`" class="min-w-0">
      <ConversationsView v-if="tab === 'gateway'" v-model:search-text="gatewayQuery" embedded />
      <LocalHistoryPanel
        v-else
        :agent="localAgent"
        :global-query="appliedQuery"
        :filters="sourceFilters"
        @reading-change="isReading = $event"
        @clear-search="localQuery = ''"
        @changed="refreshSearch"
      />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useDebouncedAction } from '@/shared/composables/useDebouncedAction'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import type { LocalAgent, HistorySource } from '@/types/agent-history'
import ConversationsView from '@/features/observability/views/ConversationsView.vue'
import LocalHistoryPanel, {
  type LocalHistoryFilters
} from '@/features/clients/history/components/LocalHistoryPanel.vue'
import WorkspaceTabs from '@/app/components/WorkspaceTabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { localHistory } from '@/api/local-sessions'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'

const route = useRoute()
const router = useRouter()
const tabs = [
  { title: '网关对话', value: 'gateway' },
  { title: 'Claude Code', value: 'claude' },
  { title: 'GPT / Codex', value: 'codex' },
  { title: 'OpenCode', value: 'opencode' },
  { title: 'pi', value: 'pi' },
  { title: 'DSH', value: 'dsh' }
]
const tab = computed({
  get: () => (tabs.some(item => item.value === route.query.tab) ? String(route.query.tab) : 'gateway'),
  set: value => {
    void router.replace({ query: { ...route.query, tab: value } })
  }
})
const localAgent = computed(() => tab.value as LocalAgent)
const sourceFilters = new Map<string, LocalHistoryFilters>()
const auth = useAuthStore()
const isReading = ref(false)
const gatewayQuery = ref('')
const localQuery = ref<string | null>('')
const appliedQuery = ref('')
const searching = ref(false)
const error = ref('')
const counts = ref<Partial<Record<LocalAgent, number>>>({})
const searchProblems = ref<HistorySource[]>([])
const otherSourceProblems = computed(() => searchProblems.value.filter(source => source.agent !== localAgent.value))
const totalMatches = computed(() => Object.values(counts.value).reduce((sum, value) => sum + (value ?? 0), 0))
const countedTabs = computed(() =>
  tabs.map(item => ({
    ...item,
    count: appliedQuery.value && item.value !== 'gateway' ? (counts.value[item.value as LocalAgent] ?? 0) : undefined
  }))
)

const localReads = useLatestLoad(searching)
const debouncedSearch = useDebouncedAction(searchLocal, 350)

function searchLocal() {
  debouncedSearch.cancel()
  const text = localQuery.value?.trim()
  if (!text) {
    clearLocalResults()
    return
  }
  if (!auth.isAuthenticated || tab.value === 'gateway' || isReading.value) return
  error.value = ''
  return localReads.run(
    signal => localHistory.list('', signal, { query: text, limit: 1 }),
    result => {
      if (isReading.value || tab.value === 'gateway') return
      counts.value = result.counts
      searchProblems.value = result.sources.filter(source => source.errorCount || source.errors.length)
      appliedQuery.value = text
    },
    cause => {
      error.value = apiErrorText(cause)
    }
  )
}

function clearLocalResults() {
  debouncedSearch.cancel()
  localReads.invalidate()
  appliedQuery.value = ''
  counts.value = {}
  searchProblems.value = []
  error.value = ''
}

function refreshSearch() {
  if (appliedQuery.value) void searchLocal()
}

watch(tab, () => {
  isReading.value = false
})
watch([localQuery, isReading, tab], () => {
  debouncedSearch.cancel()
  localReads.invalidate()
  if (!localQuery.value?.trim()) {
    clearLocalResults()
    return
  }
  if (!isReading.value && tab.value !== 'gateway' && localQuery.value.trim() !== appliedQuery.value)
    debouncedSearch.schedule()
})
watch(
  () => auth.requestSignal,
  () => {
    sourceFilters.clear()
    gatewayQuery.value = ''
    localQuery.value = ''
    clearLocalResults()
  },
  { flush: 'sync' }
)
</script>
