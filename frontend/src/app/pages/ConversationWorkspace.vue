<template>
  <div class="space-y-5">
    <header class="page-sticky-header flex flex-wrap items-center justify-between gap-4"><div><h1 class="text-2xl font-semibold">对话</h1><p class="mt-2 text-sm text-muted-foreground">网关请求与本机智能体会话</p></div><WorkspaceTabs id="conversations" v-model="tab" label="对话来源" :items="countedTabs" /></header>
    <form class="flex flex-wrap items-end gap-3 rounded-card border border-border bg-card p-4" @submit.prevent="searchLocal(true)">
      <UiInput v-model="query" label="搜索全部本机会话" placeholder="标题、项目目录、摘要或会话 ID" prepend-inner-icon="mdi-magnify" density="compact" class="min-w-60 flex-1" />
      <UiButton type="submit" variant="tonal" :loading="searching">搜索本机</UiButton><UiButton v-if="query || appliedQuery" variant="text" @click="clearSearch">清除</UiButton>
      <p class="w-full text-xs text-muted-foreground">{{ appliedQuery ? `匹配 ${totalMatches} 个本机会话，角标显示各智能体的匹配数；按 Claude Code、Codex、OpenCode、pi、DSH 顺序优先展示。` : '无需切换智能体即可搜索五类本机会话。会话内正文使用阅读器中的「查找」。' }}</p>
    </form>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <UiAlert v-for="source in sourceProblems" :key="`${source.agent}:${source.path}`" type="warning">{{ source.agent }}：{{ source.errors.join('；') }}{{ source.errorCount > source.errors.length ? `（共 ${source.errorCount} 项问题）` : '' }}</UiAlert>
    <div id="conversations-panel" role="tabpanel" :aria-labelledby="`conversations-${tab}-tab`" class="min-w-0">
      <ConversationsView v-if="tab === 'gateway'" embedded />
      <LocalHistoryPanel v-else :agent="localAgent" :global-query="appliedQuery" @changed="refreshSearch" />
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { LocalAgent, HistorySource } from '@/types/agent-history'
import ConversationsView from '@/features/observability/views/ConversationsView.vue'
import LocalHistoryPanel from '@/features/observability/components/local-history/LocalHistoryPanel.vue'
import WorkspaceTabs from '@/app/components/WorkspaceTabs.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { localHistory } from '@/features/observability/services/local-history'
import { apiErrorText } from '@/shared/services/http'
import { useAuthStore } from '@/shared/stores/auth'
const route = useRoute(), router = useRouter()
const tabs = [{ title: '网关对话', value: 'gateway' }, { title: 'Claude Code', value: 'claude' }, { title: 'GPT / Codex', value: 'codex' }, { title: 'OpenCode', value: 'opencode' }, { title: 'pi', value: 'pi' }, { title: 'DSH', value: 'dsh' }]
const tab = computed({ get: () => tabs.some(item => item.value === route.query.tab) ? String(route.query.tab) : 'gateway', set: value => { void router.replace({ query: { ...route.query, tab: value } }) } })
const localAgent = computed(() => tab.value as LocalAgent)
const auth = useAuthStore(), query = ref(''), appliedQuery = ref(''), searching = ref(false), error = ref('')
const counts = ref<Partial<Record<LocalAgent, number>>>({}), sourceProblems = ref<HistorySource[]>([])
const totalMatches = computed(() => Object.values(counts.value).reduce((sum, value) => sum + (value ?? 0), 0))
const countedTabs = computed(() => tabs.map(item => ({ ...item, count: appliedQuery.value && item.value !== 'gateway' ? counts.value[item.value as LocalAgent] ?? 0 : undefined })))
let request: AbortController | undefined, debounce: ReturnType<typeof setTimeout> | undefined
async function searchLocal(selectFirst = true) {
  clearTimeout(debounce); request?.abort()
  const text = query.value.trim()
  if (!text) { clearSearch(); return }
  const active = new AbortController(); request = active; searching.value = true; error.value = ''
  try {
    const result = await localHistory.list('', active.signal, { query: text, limit: 1 })
    if (active.signal.aborted) return
    counts.value = result.counts; sourceProblems.value = result.sources.filter(source => source.errorCount || source.errors.length); appliedQuery.value = text
    if (selectFirst) tab.value = tabs.find(item => item.value !== 'gateway' && (result.counts[item.value as LocalAgent] ?? 0) > 0)?.value ?? 'claude'
  } catch (cause) { if (!active.signal.aborted) error.value = apiErrorText(cause) }
  finally { if (request === active) searching.value = false }
}
function clearSearch() { clearTimeout(debounce); request?.abort(); query.value = ''; appliedQuery.value = ''; counts.value = {}; sourceProblems.value = []; searching.value = false; error.value = '' }
function refreshSearch() { if (appliedQuery.value) void searchLocal(false) }
watch(query, () => { request?.abort(); if (!query.value.trim()) { clearSearch(); return }; clearTimeout(debounce); debounce = setTimeout(() => { void searchLocal() }, 350) })
watch(() => auth.requestSignal, clearSearch)
onUnmounted(() => { clearTimeout(debounce); request?.abort() })
</script>
