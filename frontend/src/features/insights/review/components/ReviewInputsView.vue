<template>
  <div class="space-y-3">
    <label class="flex items-center gap-2 text-sm">
      <input
        :checked="showFiltered"
        type="checkbox"
        class="size-4 accent-primary"
        @change="emit('update:showFiltered', ($event.target as HTMLInputElement).checked)"
      />
      显示本会话被过滤的内容
    </label>
    <article
      v-for="turn in turns"
      :id="`insight-turn-${turn.number}`"
      :key="turn.number"
      tabindex="-1"
      class="scroll-mt-6 space-y-3 rounded-panel border border-border bg-card p-5 focus:outline-2 focus:outline-primary"
    >
      <h3 class="text-sm font-semibold">
        第 {{ turn.number }} 轮
        <span class="font-normal text-muted-foreground">{{ formatShortDateTime(turn.at) }}</span>
      </h3>
      <p class="max-w-[76ch] whitespace-pre-wrap [overflow-wrap:anywhere] text-sm leading-7">{{ turn.userText }}</p>
      <details v-if="turn.assistantText || turn.toolNames.length">
        <summary class="cursor-pointer text-sm text-muted-foreground">助手回复与工具</summary>
        <p
          v-if="turn.assistantText"
          class="mt-3 max-w-[76ch] whitespace-pre-wrap [overflow-wrap:anywhere] text-sm leading-6"
        >
          {{ turn.assistantText }}
        </p>
        <p v-if="turn.toolNames.length" class="mt-2 text-xs text-muted-foreground">{{ turn.toolNames.join('、') }}</p>
      </details>
      <details v-if="turn.context?.length" class="text-sm">
        <summary class="cursor-pointer text-muted-foreground">分析时参考的上下文</summary>
        <p v-if="turn.omittedEvents" class="mt-3 text-xs text-muted-foreground">
          已省略 {{ turn.omittedEvents }} 条过程记录，分析模型无法查看这些内容。
        </p>
        <div v-for="(event, i) in turn.context" :key="i" class="mt-3 rounded-control bg-muted p-3">
          <p class="text-xs font-medium">
            {{ event.role === 'assistant' ? '助手' : event.role === 'tool' ? '工具结果' : '环境与规则'
            }}{{ event.name ? ` · ${event.name}` : '' }}{{ event.model ? ` · ${event.model}` : ''
            }}{{ event.error ? ' · 执行失败' : '' }}{{ event.truncated ? ' · 内容有省略' : '' }}
          </p>
          <p
            class="mt-2 max-h-72 overflow-y-auto max-w-[76ch] whitespace-pre-wrap [overflow-wrap:anywhere] text-xs leading-6"
          >
            {{ event.text }}
          </p>
        </div>
      </details>
      <div v-if="showFiltered && turn.filtered?.length" class="space-y-2 rounded-control bg-muted p-3 text-xs">
        <div v-for="(entry, i) in turn.filtered" :key="i">
          <strong>{{ entry.rule }}</strong>
          <p class="max-w-[76ch] whitespace-pre-wrap [overflow-wrap:anywhere]">{{ entry.preview }}</p>
        </div>
      </div>
    </article>
  </div>
</template>
<script setup lang="ts">
import { formatShortDateTime } from '@/shared/utils/datetime'
import type { InsightTurn } from '@/types/insights'

defineProps<{ turns: InsightTurn[]; showFiltered: boolean }>()
const emit = defineEmits<{ 'update:showFiltered': [value: boolean] }>()
</script>
