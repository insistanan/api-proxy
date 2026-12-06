<template>
  <div class="space-y-4">
    <template v-if="report">
      <article class="rounded-panel border border-border bg-card p-5">
        <h3 class="mb-3 font-semibold">整体评价</h3>
        <p class="whitespace-pre-wrap leading-7">{{ report.content.overall }}</p>
        <ul v-if="report.content.strengths.length" class="mt-4 list-disc space-y-2 pl-5 text-sm">
          <li v-for="(strength, index) in report.content.strengths" :key="`${index}-${strength}`">{{ strength }}</li>
        </ul>
        <p class="mt-4 text-xs text-muted-foreground">
          {{ report.model }} · {{ report.channelName }} · 覆盖 {{ report.turnsCovered }} 轮 · {{ formatShortDateTime(report.createdAt) }}
        </p>
      </article>
      <p v-if="!report.content.items.length" class="p-5 text-muted-foreground">这次没有发现明显影响协作的问题。</p>
      <article v-for="(item, index) in report.content.items" :key="index" class="space-y-3 rounded-panel border border-border bg-card p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <strong>{{ reviewCategoryLabels[item.category] }} · {{ severityLabels[item.severity] }}</strong>
          <UiButton size="small" variant="text" @click="emit('jump', item.turn)">第 {{ item.turn }} 轮 ↗</UiButton>
        </div>
        <blockquote class="border-l-2 border-border pl-3 text-sm text-muted-foreground">{{ item.original }}</blockquote>
        <p>{{ item.problem }}</p>
        <p class="text-sm leading-6 text-muted-foreground">{{ item.reason }}</p>
        <div class="rounded-control bg-muted p-3">
          <p class="mb-2 text-xs font-semibold text-muted-foreground">可以这样说</p>
          <p class="whitespace-pre-wrap break-words text-sm leading-7">{{ item.improved }}</p>
        </div>
        <UiButton size="small" variant="outlined" @click="copyText(item.improved, '已复制改写')">复制改写</UiButton>
      </article>
    </template>
    <p v-else class="rounded-panel border border-dashed border-border p-8 text-center text-muted-foreground">开始复盘后，这里会展示具体问题和可以直接复制的改写。</p>
  </div>
</template>
<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { formatShortDateTime } from '@/shared/utils/datetime'
import { reviewCategoryLabels } from '@/types/insights'
import type { ReviewReport } from '@/types/insights'

const severityLabels = { high: '明显返工', medium: '多余来回', low: '轻微影响' }

defineProps<{ report?: ReviewReport }>()
const emit = defineEmits<{ jump: [turn: number] }>()
const { copyText } = useClipboard()
</script>
