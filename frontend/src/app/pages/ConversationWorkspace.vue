<template>
  <div class="space-y-4">
    <header class="page-sticky-header flex flex-wrap items-center justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold tracking-tight">对话</h1>
        <p class="mt-1 text-[13px] text-muted-foreground">网关请求与本机智能体会话</p>
      </div>
      <WorkspaceTabs id="conversations" v-model="tab" label="对话来源" :items="countedTabs" />
    </header>

    <form
      class="flex flex-wrap items-center gap-2.5 rounded-card border border-border bg-card px-3.5 py-2.5"
      @submit.prevent="submitUnifiedSearch"
    >
      <UiToggleGroup v-model="searchScope" aria-label="搜索范围" class="shrink-0">
        <UiButton value="gateway" size="x-small">网关对话</UiButton>
        <UiButton value="local" size="x-small">全部本机会话</UiButton>
      </UiToggleGroup>
      <UiInput
        v-model="query"
        :aria-label="searchScope === 'gateway' ? '搜索网关对话' : '搜索全部本机会话'"
        :placeholder="
          searchScope === 'gateway'
            ? '搜索网关对话标题、提示词、ID 或模型…'
            : '跨 5 类本机智能体搜索标题、目录、摘要或会话 ID…'
        "
        prepend-inner-icon="mdi-magnify"
        density="compact"
        hide-details
        clearable
        class="min-w-60 flex-1"
      />
      <UiButton
        v-if="searchScope === 'local'"
        type="submit"
        variant="tonal"
        size="small"
        color="primary"
        :loading="searching"
        >搜索本机</UiButton
      >
      <UiButton
        v-if="query || (searchScope === 'local' && appliedQuery)"
        variant="outlined"
        size="small"
        @click="clearSearch"
        >清除</UiButton
      >
      <span v-if="searchScope === 'local' && appliedQuery" class="text-xs text-muted-foreground">
        “{{ appliedQuery }}” · 共 {{ totalMatches }} 个本机会话
      </span>
    </form>

    <UiAlert v-if="error && searchScope === 'local'" type="error">{{ error }}</UiAlert>
    <UiAlert
      v-for="source in searchScope === 'local' ? sourceProblems : []"
      :key="`${source.agent}:${source.path}`"
      type="warning"
    >
      {{ source.agent }}：{{ source.errors.join('；')
      }}{{ source.errorCount > source.errors.length ? `（共 ${source.errorCount} 项问题）` : '' }}
    </UiAlert>

    <div id="conversations-panel" role="tabpanel" :aria-labelledby="`conversations-${tab}-tab`" class="min-w-0">
      <ConversationsView v-if="tab === 'gateway'" embedded hide-search :external-search="gatewayQuery" />
      <LocalHistoryPanel
        v-else
        :agent="localAgent"
        :global-query="appliedQuery"
        :filters="sourceFilters"
        @changed="refreshSearch"
      />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocalAgent, HistorySource } from '@/types/agent-history'
import ConversationsView from '@/features/observability/views/ConversationsView.vue'
import LocalHistoryPanel, {
  type LocalHistoryFilters
} from '@/features/clients/history/components/LocalHistoryPanel.vue'
import WorkspaceTabs from '@/app/components/WorkspaceTabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { localHistory } from '@/features/clients/history/service'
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
const searchScope = computed<'gateway' | 'local'>({
  get: () => (tab.value === 'gateway' ? 'gateway' : 'local'),
  set: scope => {
    if (scope === 'gateway' && tab.value !== 'gateway') tab.value = 'gateway'
    if (scope === 'local' && tab.value === 'gateway') tab.value = 'claude'
  }
})

const auth = useAuthStore()
const gatewayQuery = ref('')
const localQuery = ref('')
const query = computed({
  get: () => (searchScope.value === 'local' ? localQuery.value : gatewayQuery.value),
  set: (text: string | null) => {
    if (searchScope.value === 'local') localQuery.value = text ?? ''
    else gatewayQuery.value = text ?? ''
  }
})
const appliedQuery = ref('')
const searching = ref(false)
const error = ref('')
const counts = ref<Partial<Record<LocalAgent, number>>>({})
const sourceProblems = ref<HistorySource[]>([])
const totalMatches = computed(() => Object.values(counts.value).reduce((sum, value) => sum + (value ?? 0), 0))
const countedTabs = computed(() =>
  tabs.map(item => ({
    ...item,
    count: appliedQuery.value && item.value !== 'gateway' ? (counts.value[item.value as LocalAgent] ?? 0) : undefined
  }))
)

let request: AbortController | undefined
let debounce: ReturnType<typeof setTimeout> | undefined

watch(tab, () => {
  request?.abort()
  clearTimeout(debounce)
  searching.value = false
})

function submitUnifiedSearch() {
  if (searchScope.value === 'local') {
    void searchLocal(true)
  }
}

async function searchLocal(selectFirst = true) {
  clearTimeout(debounce)
  request?.abort()
  const text = localQuery.value.trim()
  if (!text) {
    clearLocalResults()
    return
  }
  const active = new AbortController()
  request = active
  searching.value = true
  error.value = ''
  try {
    const result = await localHistory.list('', active.signal, { query: text, limit: 1 })
    if (active.signal.aborted) return
    counts.value = result.counts
    sourceProblems.value = result.sources.filter(source => source.errorCount || source.errors.length)
    appliedQuery.value = text
    if (selectFirst) {
      tab.value =
        tabs.find(item => item.value !== 'gateway' && (result.counts[item.value as LocalAgent] ?? 0) > 0)?.value ??
        'claude'
    }
  } catch (cause) {
    if (!active.signal.aborted) error.value = apiErrorText(cause)
  } finally {
    if (request === active) searching.value = false
  }
}

function clearLocalResults() {
  clearTimeout(debounce)
  request?.abort()
  appliedQuery.value = ''
  counts.value = {}
  sourceProblems.value = []
  searching.value = false
  error.value = ''
}

function clearSearch() {
  query.value = ''
  if (searchScope.value === 'local') clearLocalResults()
}

function refreshSearch() {
  if (appliedQuery.value) void searchLocal(false)
}

watch(localQuery, () => {
  if (searchScope.value !== 'local') return
  request?.abort()
  if (!query.value.trim()) {
    clearLocalResults()
    return
  }
  clearTimeout(debounce)
  debounce = setTimeout(() => {
    void searchLocal()
  }, 350)
})
watch(
  () => auth.requestSignal,
  () => {
    sourceFilters.clear()
    gatewayQuery.value = ''
    localQuery.value = ''
    clearLocalResults()
  }
)
onUnmounted(() => {
  clearTimeout(debounce)
  request?.abort()
})
</script>
