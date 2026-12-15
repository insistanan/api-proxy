<template>
  <article
    class="flex min-w-0 flex-col gap-3 rounded-panel border border-border bg-card p-4 transition-colors"
    :class="selected ? 'border-primary/60 bg-primary/5' : 'hover:border-primary/30'"
  >
    <div class="flex items-start gap-3">
      <input
        :checked="selected"
        :disabled="busy"
        type="checkbox"
        :aria-label="`选择 ${entry.title}`"
        class="mt-1 size-4 shrink-0 accent-primary"
        @change="$emit('select', ($event.target as HTMLInputElement).checked)"
      />
      <h2 class="min-w-0 flex-1 break-words text-base font-semibold">{{ entry.title }}</h2>
      <span v-if="entry.pinned" class="shrink-0 text-xs text-primary">优先展示</span>
    </div>
    <div v-if="entry.tags.length" class="flex flex-wrap gap-1.5">
      <span
        v-for="tag in entry.tags"
        :key="tag"
        class="break-all rounded-control bg-muted px-2 py-1 text-xs text-muted-foreground"
        >{{ tag }}</span
      >
    </div>
    <p class="line-clamp-6 min-h-20 whitespace-pre-wrap [overflow-wrap:anywhere] text-sm leading-relaxed">
      {{ entry.content }}
    </p>
    <p class="text-xs text-muted-foreground">更新于 {{ formatDateTimeOr(entry.updatedAt, '未知') }}</p>
    <div class="flex flex-wrap items-center gap-1 border-t border-border pt-3">
      <TooltipButton
        text="复制完整正文"
        icon="mdi-content-copy"
        color="primary"
        :aria-label="`复制 ${entry.title} 的内容`"
        @click="copyText(entry.content, '提示词正文已复制')"
      />
      <TooltipButton text="分享" icon="mdi-share-variant" :aria-label="`分享 ${entry.title}`" @click="$emit('share')" />
      <TooltipButton
        text="查看 / 编辑"
        icon="mdi-pencil"
        :disabled="busy"
        :aria-label="`查看或编辑 ${entry.title}`"
        @click="$emit('edit')"
      />
      <TooltipButton
        :text="entry.pinned ? '取消优先展示' : '优先展示'"
        :icon="entry.pinned ? 'mdi-pin' : 'mdi-pin-outline'"
        :aria-pressed="entry.pinned"
        :color="entry.pinned ? 'primary' : undefined"
        :disabled="busy"
        :aria-label="entry.pinned ? `取消优先展示 ${entry.title}` : `优先展示 ${entry.title}`"
        @click="$emit('pin')"
      />
      <TooltipButton
        text="删除"
        icon="mdi-delete"
        color="error"
        :disabled="busy"
        :aria-label="`删除 ${entry.title}`"
        @click="$emit('remove')"
      />
    </div>
  </article>
</template>
<script setup lang="ts">
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import type { PromptSnippet } from '@/types/prompt-library'
defineProps<{ entry: PromptSnippet; selected: boolean; busy: boolean }>()
defineEmits<{ select: [value: boolean]; share: []; edit: []; pin: []; remove: [] }>()
const { copyText } = useClipboard()
</script>
