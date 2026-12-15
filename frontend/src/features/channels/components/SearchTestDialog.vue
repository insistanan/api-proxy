<template>
  <AppDialog
    :model-value="!!channel"
    title="搜索快捷测试"
    size="lg"
    @update:model-value="
      value => {
        if (!value) close()
      }
    "
  >
    <template #header-actions>
      <span
        v-if="channel"
        class="max-w-36 truncate rounded-badge bg-muted px-2.5 py-1 text-xs text-muted-foreground sm:max-w-72"
        :title="channel.name"
      >
        {{ channel.name }} · {{ searchProviders[channel.provider].title }}
      </span>
    </template>
    <form v-if="channel" id="search-test-form" class="space-y-4" @submit.prevent="run">
      <UiToggleGroup
        v-if="channel.capabilities.length > 1"
        v-model="operation"
        :disabled="running"
        aria-label="测试操作"
      >
        <UiButton v-for="op in channel.capabilities" :key="op" size="small" :value="op">{{
          operationTitles[op]
        }}</UiButton>
      </UiToggleGroup>
      <UiInput
        v-if="operation === 'search'"
        v-model="query"
        label="搜索内容"
        placeholder="输入要搜索的内容"
        :disabled="running"
      />
      <UiInput v-else v-model="url" label="网页地址" type="url" placeholder="https://" :disabled="running" />
      <UiAlert v-if="error" type="error">
        <span class="min-w-0 whitespace-pre-wrap break-words">{{ error }}</span>
        <div v-if="failedId" class="flex items-center gap-1 text-xs">
          <code class="break-all">{{ failedId }}</code>
          <UiButton
            icon="mdi-content-copy"
            variant="text"
            size="x-small"
            aria-label="复制请求 ID"
            title="复制请求 ID"
            @click="copyText(failedId, '已复制请求 ID')"
          />
        </div>
      </UiAlert>
      <section v-if="result" class="overflow-hidden rounded-card border border-border" aria-label="测试结果">
        <header
          class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-3 text-xs"
        >
          <span class="font-medium text-success">{{ summary }}</span>
          <span class="flex items-center gap-1 text-muted-foreground">
            <code class="break-all">{{ result.requestId }}</code>
            <UiButton
              icon="mdi-content-copy"
              variant="text"
              size="x-small"
              aria-label="复制请求 ID"
              title="复制请求 ID"
              @click="copyText(result.requestId, '已复制请求 ID')"
            />
          </span>
        </header>
        <ol v-if="result.results" class="max-h-96 divide-y divide-border overflow-y-auto">
          <li v-for="(hit, index) in result.results" :key="index" class="space-y-1 px-4 py-3 text-sm">
            <a
              :href="hit.url"
              target="_blank"
              rel="noopener noreferrer"
              class="break-words font-medium text-primary hover:underline"
              >{{ hit.title }}</a
            >
            <p class="break-all text-xs text-muted-foreground">
              {{ hit.url }}<template v-if="hit.publishedAt"> · {{ hit.publishedAt }}</template>
            </p>
            <p v-if="hit.snippet" class="line-clamp-4 whitespace-pre-wrap break-words leading-6">{{ hit.snippet }}</p>
          </li>
        </ol>
        <div v-else-if="result.document" class="space-y-2 px-4 py-3 text-sm">
          <p v-if="result.document.title" class="break-words font-medium">{{ result.document.title }}</p>
          <pre class="max-h-96 overflow-y-auto whitespace-pre-wrap break-words font-sans leading-6">{{
            result.document.content
          }}</pre>
        </div>
        <JsonPreviewTrigger
          v-else-if="result.mode === 'raw'"
          class="px-4 py-3"
          :data="result.raw"
          title="原始结果"
          label="查看原始结果"
        />
      </section>
    </form>
    <template #actions>
      <UiButton v-if="running" variant="outlined" @click="stop">停止</UiButton>
      <UiButton
        type="submit"
        form="search-test-form"
        color="primary"
        prepend-icon="mdi-send"
        :disabled="!input.trim()"
        :loading="running"
        >发送测试</UiButton
      >
    </template>
  </AppDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch, onUnmounted } from 'vue'
import { searchApi } from '@/api/search'
import type { SearchChannel, SearchOperation, SearchTestResult } from '@/types/search'
import { ApiError, apiErrorText } from '@/shared/services/http'
import { useClipboard } from '@/shared/composables/useClipboard'
import AppDialog from '@/shared/components/overlay/AppDialog.vue'
import JsonPreviewTrigger from '@/shared/components/data/JsonPreviewTrigger.vue'
import UiButton from '@/shared/ui/button/Button.vue'
import UiToggleGroup from '@/shared/ui/button/ToggleGroup.vue'
import UiInput from '@/shared/ui/field/Input.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import { operationTitles, searchProviders } from '@/features/channels/utils/searchProviders'

const props = defineProps<{ channel: SearchChannel | null }>()
const emit = defineEmits<{ close: []; tested: [] }>()

const { copyText } = useClipboard()
const operation = ref<SearchOperation>('search')
const query = ref<string | null>('')
const url = ref<string | null>('')
const input = computed(() => (operation.value === 'search' ? query.value : url.value) ?? '')
const running = ref(false)
const error = ref('')
const failedId = ref('')
const result = ref<SearchTestResult>()
let controller: AbortController | undefined

const summary = computed(() => {
  const value = result.value
  if (!value) return ''
  let detail = '原始结果' + (value.truncated ? '（已截断）' : '')
  if (value.results) detail = `${value.results.length} 条结果`
  if (value.document) detail = `${value.document.content.length} 字符${value.document.truncated ? '（已截断）' : ''}`
  return `成功 · ${value.durationMs} ms · ${detail}`
})

function clearResult() {
  error.value = ''
  failedId.value = ''
  result.value = undefined
}

function stop() {
  controller?.abort()
  controller = undefined
  running.value = false
}

function close() {
  stop()
  emit('close')
}

async function run() {
  const channel = props.channel
  const value = input.value.trim()
  if (!channel || !value || running.value) return
  stop()
  const current = new AbortController()
  controller = current
  running.value = true
  clearResult()
  try {
    const response = await searchApi.test(channel.id, operation.value, value, current.signal)
    if (controller === current) result.value = response
  } catch (cause) {
    if (current.signal.aborted) return
    error.value = apiErrorText(cause)
    const details = cause instanceof ApiError && cause.details
    if (details && typeof details === 'object' && 'requestId' in details && typeof details.requestId === 'string') {
      failedId.value = details.requestId
    }
  } finally {
    if (controller === current) {
      controller = undefined
      running.value = false
      emit('tested')
    }
  }
}

watch(
  () => props.channel?.id,
  () => {
    stop()
    operation.value = props.channel?.capabilities[0] ?? 'search'
    query.value = '今日科技新闻'
    url.value = 'https://example.com'
    clearResult()
  },
  { immediate: true }
)

watch(operation, clearResult)

onUnmounted(stop)
</script>
