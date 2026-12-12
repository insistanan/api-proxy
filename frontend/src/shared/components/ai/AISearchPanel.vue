<template>
  <section class="border-b border-border pb-4" aria-label="AI 搜索">
    <UiButton variant="text" size="small" prepend-icon="mdi-robot-outline" :aria-expanded="expanded" @click="toggle">
      {{ expanded ? '退出 AI 搜索' : 'AI 搜索' }}
    </UiButton>
    <div v-if="expanded" class="mt-2">
    <p class="mb-2 text-xs text-muted-foreground">{{ scope }} · {{ items.length }} 项可供搜索</p>
    <div class="flex flex-wrap items-end gap-2">
      <UiInput v-model="query" class="min-w-[min(100%,15rem)] flex-1" label="告诉 AI 你想找什么" placeholder="描述用途、内容、标签、分类或分组" :disabled="loading" @keydown.enter="submitQuery" />
      <UiButton color="primary" prepend-icon="mdi-robot-outline" :loading="loading" :disabled="!query.trim() || !items.length" @click="search">AI 搜索</UiButton>
      <UiButton v-if="loading" variant="text" @click="cancel">取消</UiButton>
      <UiButton v-else-if="selectedIds !== null" variant="text" @click="clear">恢复原筛选</UiButton>
    </div>
    <p v-if="loading" role="status" class="mt-3 text-sm text-muted-foreground">正在读取并筛选内容，内容较多时需要更长时间…</p>
    <UiAlert v-if="error" type="error" class="mt-3">{{ error }}</UiAlert>
    <div v-if="selectedIds !== null" class="mt-4 max-h-48 space-y-2 overflow-auto break-words text-sm" aria-live="polite">
      <p class="font-medium">{{ answer }}</p>
      <p v-for="item in selectedItems" :key="item.id"><strong>{{ item.title }}：</strong>{{ reasons[item.id] }}</p>
      <p v-if="!selectedItems.length" class="text-muted-foreground">没有符合要求的内容，可以换一种描述再搜索。</p>
    </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { useAuthStore } from '@/shared/stores/auth'
import type { AISearch, AISearchItem } from '@/types/ai'

const props = defineProps<{
  scope: string
  items: AISearchItem[]
  searcher: AISearch
  prepare?: (items: AISearchItem[], signal: AbortSignal) => Promise<AISearchItem[]>
}>()
const selectedIds = defineModel<string[] | null>('selectedIds', { default: null })
const query = ref(''), loading = ref(false), error = ref(''), answer = ref('')
const reasons = ref<Record<string, string>>({})
const selectedItems = computed(() => props.items.filter(item => selectedIds.value?.includes(item.id)))
const auth = useAuthStore()
let controller: AbortController | undefined

const expanded = ref(false)
function toggle() {
  expanded.value = !expanded.value
  if (!expanded.value) { clear(); query.value = '' }
}
function cancel() {
  controller?.abort()
  controller = undefined
  loading.value = false
}
function clear() {
  cancel()
  selectedIds.value = null
  answer.value = ''; reasons.value = {}; error.value = ''
}
watch(() => auth.generation, () => { clear(); query.value = '' }, { flush: 'sync' })
watch(() => props.items, clear)
onScopeDispose(cancel)

function submitQuery(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  event.preventDefault()
  void search()
}

async function search() {
  if (!query.value.trim() || !props.items.length || loading.value) return
  clear()
  const request = new AbortController()
  controller = request
  loading.value = true
  const signal = AbortSignal.any([request.signal, auth.requestSignal])
  try {
    const items = props.prepare ? await props.prepare([...props.items], signal) : [...props.items]
    signal.throwIfAborted()
    const result = await props.searcher({ scope: props.scope, query: query.value.trim(), items }, signal)
    if (controller !== request || signal.aborted) return
    selectedIds.value = result.selectedIds
    reasons.value = result.reasons
    answer.value = result.answer
  } catch (cause) {
    if (controller === request && !signal.aborted) error.value = cause instanceof Error ? cause.message : 'AI 搜索失败'
    request.abort()
  } finally {
    if (controller === request) { loading.value = false; controller = undefined }
  }
}
</script>
