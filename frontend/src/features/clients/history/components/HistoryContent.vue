<template>
  <div>
    <template v-if="block.kind === 'image'">
      <UiButton v-if="!image" size="small" variant="tonal" :loading="loading" @click="loadImage">查看图片</UiButton>
      <img v-else :src="image" alt="会话中记录的图片" class="max-h-120 max-w-full rounded-control object-contain" />
    </template>
    <div v-else-if="hit" class="rounded-control border border-primary/30 bg-primary/5 p-3">
      <p class="mb-2 text-xs text-muted-foreground">
        {{ label }} · 搜索命中原文<span v-if="contentOffset">（从第 {{ contentOffset + 1 }} 个字符展示）</span>
      </p>
      <p v-if="loading" class="text-sm text-muted-foreground" role="status">正在读取命中内容…</p>
      <HistoryHighlight v-else :text="text" :offset="hit.offset - contentOffset" :length="hit.length" />
      <UiButton size="small" variant="text" @click="copyText(text, '当前原文已复制')">复制当前原文</UiButton>
    </div>
    <HistoryMarkdown v-else-if="block.kind === 'text'" :text="text" />
    <details v-else class="rounded-control border border-border p-3" :class="block.error ? 'border-destructive' : ''">
      <summary class="cursor-pointer text-sm font-medium">
        {{ label }} <span v-if="block.name">· {{ block.name }}</span
        ><span v-if="block.callId" class="ml-2 text-xs text-muted-foreground">{{ block.callId }}</span>
      </summary>
      <HistoryDiff v-if="isDiff" :text="text" class="mt-3" />
      <HistoryMarkdown v-else-if="block.kind === 'thinking'" :text="text" class="mt-3" />
      <HistoryCode v-else :text="formattedText" :language="isJSON ? 'json' : ''" class="mt-3" />
      <UiButton v-if="hasMore" size="small" variant="text" :loading="loading" @click="loadMore">继续读取原文</UiButton>
    </details>
    <UiButton v-if="block.kind === 'text' && hasMore" size="small" variant="text" :loading="loading" @click="loadMore"
      >继续读取原文</UiButton
    >
    <UiAlert v-if="error" type="error" class="mt-2">{{ error }}</UiAlert>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { HistoryBlock, HistoryMatch } from '@/types/agent-history'
import { localHistory } from '@/features/clients/history/service'
import { apiErrorText } from '@/shared/services/http'
import UiButton from '@/shared/ui/button/Button.vue'
import UiAlert from '@/shared/ui/feedback/Alert.vue'
import HistoryMarkdown from '@/shared/components/data/MarkdownContent.vue'
import HistoryCode from '@/shared/components/data/CodeContent.vue'
import HistoryDiff from '@/shared/components/data/DiffContent.vue'
import HistoryHighlight from '@/features/clients/history/components/HistoryHighlight.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'

const props = defineProps<{
  sessionKey: string
  revision: string
  message: number
  index: number
  block: HistoryBlock
  hit?: HistoryMatch
}>()
const { copyText } = useClipboard()
const contentOffset = ref(0)
const text = ref(props.block.text),
  error = ref(''),
  loading = ref(false),
  hasMore = ref(Boolean(props.block.more)),
  image = ref('')
const content = useLatestLoad(loading)
const read = (offset: number, signal: AbortSignal) =>
  localHistory.content(props.sessionKey, props.revision, props.message, props.index, offset, signal)
const report = (cause: unknown) => {
  error.value = apiErrorText(cause)
}
const label = computed(() => {
  const names: Record<string, string> = {
    text: '正文',
    thinking: '思考',
    tool_call: '工具调用',
    tool_result: '工具结果',
    diff: '改动记录',
    notice: '记录说明'
  }
  return names[props.block.kind] ?? props.block.kind
})
const isDiff = computed(
  () =>
    props.block.kind === 'diff' ||
    (props.block.kind === 'tool_call' && /edit|patch/i.test(props.block.name ?? '')) ||
    /^(?:diff --git |\*\*\* Begin Patch|@@ -\d)/m.test(text.value)
)
const parsedJSON = computed(() => {
  if (!/^\s*[[{]/.test(text.value)) return undefined
  try {
    return JSON.stringify(JSON.parse(text.value), null, 2)
  } catch {
    return undefined
  }
})
const isJSON = computed(() => parsedJSON.value !== undefined)
const formattedText = computed(() => parsedJSON.value ?? text.value)

function loadMore() {
  if (loading.value) return
  error.value = ''
  const offset = contentOffset.value + [...text.value].length
  return content.run(
    signal => read(offset, signal),
    result => {
      if (!result.text && offset < result.total) throw new Error('正文读取提前结束，请刷新会话后重试')
      text.value += result.text
      hasMore.value = contentOffset.value + [...text.value].length < result.total
    },
    report
  )
}
function loadImage() {
  if (loading.value) return
  error.value = ''
  return content.run(
    async signal => {
      let value = '',
        total = 1,
        offset = 0
      while (offset < total) {
        const result = await read(offset, signal)
        signal.throwIfAborted()
        total = result.total
        value += result.text
        offset += [...result.text].length
        if (total > 12 * 1024 * 1024) throw new Error('图片超过 12 MiB 展示上限')
        if (!result.text && offset < total) throw new Error('图片读取提前结束')
      }
      if (!/^data:image\/(?:png|jpeg|webp|gif);base64,[a-z0-9+/=\s]+$/i.test(value))
        throw new Error('仅直接展示记录内的 PNG、JPEG、WebP、GIF 图片；外部图片地址与文件路径不自动加载')
      return value
    },
    value => {
      image.value = value
    },
    report
  )
}
watch(
  () => [props.sessionKey, props.revision, props.message, props.index, props.block, props.hit] as const,
  () => {
    content.invalidate()
    text.value = props.block.text
    contentOffset.value = 0
    hasMore.value = Boolean(props.block.more)
    error.value = ''
    image.value = ''
    const hit = props.hit
    if (!hit || hit.offset + hit.length <= [...text.value].length) return
    const offset = Math.max(0, hit.offset - 2000)
    void content.run(
      signal => read(offset, signal),
      result => {
        const length = [...result.text].length
        if (length < hit.offset + hit.length - offset) throw new Error('未能完整读取搜索命中原文，请刷新后重新查找')
        text.value = result.text
        contentOffset.value = offset
        hasMore.value = offset + length < result.total
      },
      report
    )
  },
  { immediate: true }
)
</script>
