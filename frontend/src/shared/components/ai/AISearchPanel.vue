<template>
  <section class="min-w-0 space-y-2" :aria-label="scope + '搜索'">
    <div class="flex flex-wrap items-center gap-2">
      <UiInput
        :model-value="query" class="min-w-[min(100%,14rem)] flex-1" prepend-inner-icon="mdi-magnify"
        :aria-label="'搜索' + scope" :placeholder="'搜索' + scope + '名称、内容，或描述你想完成的任务…'"
        clearable hide-details @update:model-value="update($event ?? '')" @keydown.enter="submit" />
      <UiButton color="primary" :disabled="!query.trim() || !items.length" :loading="loading" @click="search">搜索</UiButton>
      <UiButton v-if="loading" variant="text" @click="cancel">取消</UiButton>
    </div>
    <div class="flex flex-wrap items-center gap-1">
      <UiButton
        v-for="m in modes" :key="m.id" size="small" :variant="mode === m.id ? 'tonal' : 'text'"
        :color="mode === m.id ? 'primary' : undefined" :active="mode === m.id" @click="choose(m.id)">{{ m.title }}</UiButton>
      <UiButton variant="text" size="small" class="ml-auto" @click="settings = true">搜索设置</UiButton>
    </div>
    <p v-if="loading || answer" class="text-sm text-muted-foreground" role="status">{{ loading ? stage : answer }}</p>
    <UiAlert v-if="warning" type="warning">{{ warning }}</UiAlert>
    <UiAlert v-if="error" type="error">{{ error }}</UiAlert>
    <div v-if="explanations.length" class="max-h-48 space-y-1 overflow-auto text-sm">
      <p v-for="item in explanations" :key="item.id"><strong>{{ item.title }}：</strong>{{ reasons[item.id] }}</p>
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
import type { AISearch, AISearchItem } from '@/types/ai'

const props = defineProps<{ scope: string; items: AISearchItem[]; searcher: AISearch }>()
const selectedIds = defineModel<string[] | null>('selectedIds', { default: null })
const library = ref<InstanceType<typeof SearchLibrary>>()
function closeSettings() {
  library.value?.close(() => {settings.value = false})
}
const modes = [{ id: 'keyword', title: '关键词' }, { id: 'smart', title: '智能搜索' }, { id: 'deep', title: '深度搜索' }]
const mode = ref('smart'), query = ref(''), loading = ref(false), settings = ref(false)
const error = ref(''), warning = ref(''), stage = ref(''), answer = ref('')
const reasons = ref<Record<string, string>>({})
const explanations = computed(() => props.items.filter(item => reasons.value[item.id]))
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
  answer.value = ''; warning.value = ''; error.value = ''; reasons.value = {}
}
function refresh() {
  refreshController?.abort()
  const current = new AbortController()
  refreshController = current
  ready = searchLibrary.refresh(props.scope, props.items, AbortSignal.any([current.signal, auth.requestSignal]))
    .then(() => undefined)
    .catch(e => {
      if (current.signal.aborted) return
      ready = undefined
      error.value = '更新索引失败，' + (e instanceof Error ? e.message : String(e))
    })
}
watch(() => props.items, () => { clear(); refresh(); if (query.value.trim()) update(query.value) }, { immediate: true })
watch(() => auth.generation, () => { clear(); refreshController?.abort(); query.value = ''; settings.value = false }, { flush: 'sync' })
onScopeDispose(() => { cancel(); refreshController?.abort() })
function update(value: string) {
  query.value = value
  cancel()
  if (!value.trim()) { clear(); return }
  if (mode.value === 'deep') { clear(); return }
  timer = setTimeout(() => void search(), mode.value === 'keyword' ? 100 : 350)
}
function choose(id: string) {
  mode.value = id
  clear()
  if (query.value.trim() && id !== 'deep') void search()
}
function submit(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  void search()
}
async function search() {
  if (!query.value.trim() || !props.items.length) return
  cancel()
  const request = new AbortController()
  controller = request
  const signal = AbortSignal.any([request.signal, auth.requestSignal])
  loading.value = true
  error.value = warning.value = ''
  reasons.value = {}
  stage.value = '正在检索…'
  try {
    if (!ready) refresh()
    await ready
    signal.throwIfAborted()
    if (!ready) return
    const data = { scope: props.scope, query: query.value.trim() }
    const run = async (kind: string, candidates?: string[]) => {
      const result = await props.searcher({ ...data, mode: kind, candidates }, signal)
      signal.throwIfAborted()
      selectedIds.value = result.selectedIds
      reasons.value = result.reasons
      answer.value = result.answer
      if (result.warning) warning.value = result.warning
      return result.semantic
    }
    const semantic = await run('keyword')
    if (mode.value === 'keyword') return
    if (semantic) {
      stage.value = '正在匹配语义…'
      await run('smart')
    }
    if (mode.value === 'deep' && selectedIds.value?.length) {
      stage.value = '正在用 AI 精排…'
      await run('deep', selectedIds.value ?? [])
    }
  } catch (e) {
    if (signal.aborted) return
    const detail = e instanceof Error ? e.message : String(e)
    if (stage.value.includes('精排')) {
      warning.value = [warning.value, `已保留初步结果。${detail}`].filter(Boolean).join(' ')
    } else {
      error.value = detail
    }
  } finally {
    if (controller === request) { loading.value = false; controller = undefined }
  }
}
</script>
