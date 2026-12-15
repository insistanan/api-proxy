<template>
  <section class="min-w-0 space-y-2" :aria-label="scope + '搜索'">
    <div class="flex flex-wrap items-center gap-2">
      <UiInput
        :model-value="query"
        class="min-w-[min(100%,14rem)] flex-1"
        prepend-inner-icon="mdi-magnify"
        :aria-label="'搜索' + scope"
        :placeholder="'搜索' + scope + '名称、简介，或描述你想完成的任务…'"
        clearable
        hide-details
        @update:model-value="update($event ?? '')"
        @keydown.enter="submit"
      />
      <UiButton color="primary" :disabled="!query.trim() || !items.length" :loading="loading" @click="search(true)"
        >搜索</UiButton
      >
      <UiButton v-if="loading" variant="text" @click="cancel">取消</UiButton>
    </div>
    <div class="flex flex-wrap items-center gap-1">
      <UiButton
        v-for="m in modes"
        :key="m.id"
        size="small"
        :variant="mode === m.id ? 'tonal' : 'text'"
        :color="mode === m.id ? 'primary' : undefined"
        :active="mode === m.id"
        @click="choose(m.id)"
        >{{ m.title }}</UiButton
      >
      <UiButton variant="text" size="small" class="ml-auto" @click="settings = true">搜索设置</UiButton>
    </div>
    <p v-if="loading || answer" class="text-sm text-muted-foreground" role="status">{{ loading ? stage : answer }}</p>
    <UiAlert v-if="warning" type="warning">{{ warning }}</UiAlert>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <div v-if="explanations.length" class="max-h-48 space-y-1 overflow-auto text-sm">
      <p v-for="item in explanations" :key="item.id">
        <strong>{{ item.title }}：</strong>{{ reasons[item.id] }}
      </p>
    </div>
    <AppDialog v-model="settings" :cancel-action="closeSettings" title="搜索设置" size="lg">
      <SearchLibrary v-if="settings" ref="library" embedded />
    </AppDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import SearchLibrary from './SearchLibrary.vue'
import { searchLibrary } from '@/shared/services/searchLibrary'
import { useAuthStore } from '@/shared/stores/auth'
import type { AISearch, AISearchItem, AISearchResult } from '@/types/ai'

const props = defineProps<{ scope: string; items: AISearchItem[]; searcher: AISearch }>()
const selectedIds = defineModel<string[] | null>('selectedIds', { default: null })
const library = ref<InstanceType<typeof SearchLibrary>>()
function closeSettings() {
  library.value?.close(() => {
    settings.value = false
  })
}
const modes = [
  { id: 'smart', title: '智能搜索' },
  { id: 'keyword', title: '关键词' }
]
const mode = ref('smart'),
  query = ref(''),
  loading = ref(false),
  settings = ref(false)
const error = ref(''),
  warning = ref(''),
  stage = ref(''),
  answer = ref('')
const reasons = ref<Record<string, string>>({})
const explanations = computed(() => {
  const byId = new Map(props.items.map(item => [item.id, item]))
  const seen = new Set<string>()
  const ordered: AISearchItem[] = []
  for (const id of selectedIds.value ?? []) {
    if (seen.has(id) || !reasons.value[id]) continue
    const item = byId.get(id)
    if (!item) continue
    seen.add(id)
    ordered.push(item)
  }
  return ordered.length ? ordered : props.items.filter(item => reasons.value[item.id])
})
const auth = useAuthStore()
let timer: ReturnType<typeof setTimeout> | undefined
let controller: AbortController | undefined
let refreshController: AbortController | undefined
let ready: Promise<void> | undefined
function cancel() {
  clearTimeout(timer)
  controller?.abort()
  controller = undefined
  loading.value = false
}
function clear() {
  cancel()
  selectedIds.value = null
  answer.value = ''
  warning.value = ''
  error.value = ''
  reasons.value = {}
}
function refresh() {
  refreshController?.abort()
  const current = new AbortController()
  refreshController = current
  ready = searchLibrary
    .refresh(props.scope, props.items, AbortSignal.any([current.signal, auth.requestSignal]))
    .then(() => undefined)
    .catch(e => {
      if (current.signal.aborted) return
      ready = undefined
      error.value = '更新索引失败，' + (e instanceof Error ? e.message : String(e))
    })
}
watch(
  () => props.items,
  () => {
    clear()
    refresh()
    if (query.value.trim()) update(query.value)
  },
  { immediate: true }
)
watch(
  () => auth.generation,
  () => {
    clear()
    refreshController?.abort()
    query.value = ''
    settings.value = false
  },
  { flush: 'sync' }
)
onScopeDispose(() => {
  cancel()
  refreshController?.abort()
})
function update(value: string) {
  query.value = value
  cancel()
  if (!value.trim()) {
    clear()
    return
  }
  timer = setTimeout(() => void search(false), mode.value === 'keyword' ? 100 : 250)
}
function choose(id: string) {
  mode.value = id
  clear()
  if (query.value.trim()) void search(false)
}
function submit(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  void search(true)
}
async function search(withAI = true) {
  if (!query.value.trim() || !props.items.length) return
  cancel()
  const request = new AbortController()
  controller = request
  const signal = AbortSignal.any([request.signal, auth.requestSignal])
  loading.value = true
  error.value = warning.value = ''
  reasons.value = {}
  stage.value = '正在检索…'
  let initial: AISearchResult | undefined
  let expanding = false
  try {
    if (!ready) refresh()
    await ready
    signal.throwIfAborted()
    if (!ready) return
    const data = { scope: props.scope, query: query.value.trim() }
    if (mode.value === 'keyword') {
      const result = await props.searcher({ ...data, mode: 'keyword' }, signal)
      signal.throwIfAborted()
      selectedIds.value = result.selectedIds
      reasons.value = result.reasons
      answer.value = result.answer
      if (result.warning) warning.value = result.warning
      return
    }
    initial = await props.searcher({ ...data, mode: 'smart', localOnly: !withAI }, signal)
    signal.throwIfAborted()
    if (initial.warning) warning.value = initial.warning
    const willExpand = withAI && !!initial.canExpand
    if (!willExpand || initial.selectedIds.length > 0) {
      selectedIds.value = initial.selectedIds
      reasons.value = initial.reasons
      answer.value =
        !withAI && initial.canExpand ? `${initial.answer} · 按回车或点击搜索进行 AI 意图补充` : initial.answer
    }
    if (!willExpand) return
    expanding = true
    stage.value = '正在用 AI 意图补充…'
    const expanded = await props.searcher({ ...data, mode: 'expand', candidates: initial.selectedIds }, signal)
    signal.throwIfAborted()
    selectedIds.value = expanded.selectedIds
    reasons.value = expanded.reasons
    answer.value = expanded.answer
    if (expanded.warning) warning.value = [warning.value, expanded.warning].filter(Boolean).join(' ')
  } catch (e) {
    if (signal.aborted) return
    const detail = e instanceof Error ? e.message : String(e)
    if (expanding && initial) {
      selectedIds.value = initial.selectedIds
      reasons.value = initial.reasons
      answer.value = initial.answer
      warning.value = [warning.value, `已保留初步结果。${detail}`].filter(Boolean).join(' ')
    } else {
      error.value = detail
    }
  } finally {
    if (controller === request) {
      loading.value = false
      controller = undefined
    }
  }
}
</script>
