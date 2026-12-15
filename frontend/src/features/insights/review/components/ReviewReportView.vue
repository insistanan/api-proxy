<template>
  <div class="space-y-4">
    <template v-if="report">
      <article class="rounded-panel border border-border bg-card p-5">
        <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h3 class="font-semibold">核心结论</h3>
          <span class="text-xs text-muted-foreground">
            {{ report.model }} · {{ report.channelName }} · 覆盖 {{ report.turnsCovered }} 轮 ·
            {{ formatShortDateTime(report.createdAt) }}
          </span>
        </div>
        <p class="max-w-[76ch] whitespace-pre-wrap leading-7 [overflow-wrap:anywhere]">{{ report.content.overall }}</p>
      </article>
      <template v-if="report.content.items.length">
        <article
          v-for="(item, index) in report.content.items"
          :key="index"
          class="space-y-3 rounded-panel border border-border bg-card p-5"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <strong>{{ reviewCategoryLabels[item.category] }} · {{ severityLabels[item.severity] }}</strong>
            <div class="flex items-center gap-2">
              <UiButton size="small" variant="outlined" @click="copyText(item.improved, '已复制改写')"
                >复制改写</UiButton
              >
              <UiButton size="small" variant="text" @click="emit('jump', item.turn)">第 {{ item.turn }} 轮 ↗</UiButton>
            </div>
          </div>
          <p class="font-medium">{{ item.problem }}</p>
          <div class="rounded-control bg-muted p-3">
            <p class="mb-1.5 text-xs font-semibold text-muted-foreground">可以直接这样说</p>
            <p class="whitespace-pre-wrap break-words text-sm leading-7">{{ item.improved }}</p>
          </div>
          <p class="text-sm leading-6 text-muted-foreground">{{ item.reason }}</p>
          <blockquote class="border-l-2 border-border pl-3 text-xs text-muted-foreground">
            原话：{{ item.original }}
          </blockquote>
        </article>
      </template>
      <p v-else class="rounded-panel border border-border bg-card p-5 text-sm text-muted-foreground">
        这次没有发现明显影响协作的问题。
      </p>
      <article v-if="report.content.strengths.length" class="rounded-panel border border-border bg-card p-5">
        <h3 class="mb-2 text-sm font-semibold text-muted-foreground">做得好的地方</h3>
        <ul class="list-disc space-y-1.5 pl-5 text-sm">
          <li v-for="(strength, index) in report.content.strengths" :key="`${index}-${strength}`">{{ strength }}</li>
        </ul>
      </article>
    </template>
    <p v-else class="rounded-panel border border-dashed border-border p-8 text-center text-muted-foreground">
      点击「开始复盘」，生成提问分析与改写建议。
    </p>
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
