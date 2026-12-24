<template>
  <article :data-message-index="index" class="min-w-0 rounded-card border" :class="appearance.card">
    <header class="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs tabular-nums text-muted-foreground">
      <span class="rounded-badge px-2 py-1 font-semibold" :class="appearance.badge">{{ appearance.name }}</span>
      <span>#{{ index + 1 }}</span>
      <span v-if="message.time">{{ formatShortDateTime(message.time) }}</span>
      <span
        v-if="message.model"
        :title="message.model"
        class="max-w-full truncate rounded-badge bg-muted px-2 py-1 font-mono"
        >{{ message.model }}</span
      >
      <span v-for="(value, name) in message.usage" :key="name">{{ usageText(String(name), value) }}</span>
      <UiButton
        v-if="copyBlocks.length"
        class="ml-auto"
        size="x-small"
        variant="text"
        icon="mdi-content-copy"
        aria-label="复制正文"
        title="复制正文"
        :loading="isCopying"
        @click="copyMessage"
      />
    </header>
    <div class="min-w-0 space-y-3">
      <HistoryContent
        v-for="item in blocks"
        :key="item.index"
        :session-key="sessionKey"
        :revision="revision"
        :message="index"
        :index="item.index"
        :block="item.block"
        :hit="hit?.block === item.index ? hit : undefined"
        :expansion="expansion"
      />
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { localHistory } from '@/api/local-sessions'
import type { HistoryBlock, HistoryMatch, HistoryMessage } from '@/types/agent-history'
import HistoryContent from '@/features/clients/history/components/HistoryContent.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { useLatestLoad } from '@/shared/composables/useLatestLoad'
import { useToast } from '@/shared/composables/useToast'
import { apiErrorText } from '@/shared/services/http'
import UiButton from '@/shared/ui/button/Button.vue'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { formatNumber } from '@/shared/utils/format'

const props = defineProps<{
  sessionKey: string
  revision: string
  message: HistoryMessage
  index: number
  blocks: Array<{ block: HistoryBlock; index: number }>
  hit?: HistoryMatch
  expansion: { version: number; expanded: boolean }
}>()
const appearance = computed(() => {
  switch (props.message.role) {
    case 'user':
      return {
        name: '你',
        card: 'border-primary/25 border-l-4 border-l-primary bg-primary/5 p-4',
        badge: 'bg-primary/15 text-primary'
      }
    case 'assistant':
      return { name: 'Agent', card: 'border-border bg-card p-4', badge: 'bg-info/10 text-info' }
    case 'tool':
      return { name: '工具', card: 'border-transparent bg-muted/30 px-3 py-2', badge: 'bg-muted text-muted-foreground' }
    default:
      return {
        name: props.message.role === 'system' ? '系统' : props.message.role,
        card: 'border-dashed border-border p-3',
        badge: 'bg-muted text-muted-foreground'
      }
  }
})

const USAGE_LABELS: Record<string, string> = {
  input: '输入',
  output: '输出',
  cacheRead: '缓存读取',
  cacheWrite: '缓存写入'
}
function usageText(name: string, value: number) {
  if (name === 'cost') return `费用 $${value.toFixed(4)}`
  return `${USAGE_LABELS[name] ?? name} ${formatNumber(value)}`
}

const { copyText } = useClipboard()
const { showToast } = useToast()
const isCopying = ref(false)
const copies = useLatestLoad(isCopying)
const copyBlocks = computed(() => {
  const text = props.blocks.filter(({ block }) => block.kind === 'text' && block.text)
  return text.length ? text : props.blocks.filter(({ block }) => block.kind !== 'image' && block.text)
})

function copyMessage() {
  const { sessionKey, revision, index } = props
  return copies.run(
    async signal => {
      const parts: string[] = []
      for (const item of copyBlocks.value) {
        const chunks = [item.block.text]
        if (item.block.more) {
          let offset = [...item.block.text].length
          while (true) {
            const result = await localHistory.content(sessionKey, revision, index, item.index, offset, signal)
            signal.throwIfAborted()
            chunks.push(result.text)
            offset += [...result.text].length
            if (offset >= result.total) break
            if (!result.text) throw new Error('未能读取完整正文，请刷新后重试')
          }
        }
        parts.push(chunks.join(''))
      }
      return parts.join('\n\n')
    },
    async text => {
      await copyText(text, '正文已复制')
    },
    cause => showToast(apiErrorText(cause), 'error')
  )
}
</script>
