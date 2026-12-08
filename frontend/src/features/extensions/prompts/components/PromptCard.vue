<template>
  <article class="flex min-w-0 flex-col gap-3 rounded-panel border border-border bg-card p-4">
    <div class="flex items-start gap-3">
      <input :checked="selected" type="checkbox" :aria-label="`选择 ${entry.title}`" class="mt-1 size-4 shrink-0 accent-primary" @change="$emit('select', ($event.target as HTMLInputElement).checked)" />
      <h2 class="min-w-0 flex-1 break-words text-base font-semibold">{{ entry.title }}</h2>
      <span v-if="entry.pinned" class="shrink-0 text-xs text-primary">已置顶</span>
    </div>
    <div v-if="entry.tags.length" class="flex flex-wrap gap-1.5"><span v-for="tag in entry.tags" :key="tag" class="break-all rounded-control bg-muted px-2 py-1 text-xs text-muted-foreground">{{ tag }}</span></div>
    <p class="line-clamp-5 whitespace-pre-wrap break-words text-sm leading-relaxed text-muted-foreground">{{ entry.content }}</p>
    <p class="mt-auto text-xs text-muted-foreground">更新于 {{ formatDateTimeOr(entry.updatedAt, '未知') }}</p>
    <div class="flex flex-wrap items-center gap-2 border-t border-border pt-3">
      <UiButton color="primary" size="small" prepend-icon="mdi-content-copy" @click="copyText(entry.content, '提示词正文已复制')">复制内容</UiButton>
      <UiButton size="small" variant="tonal" @click="$emit('share')">分享</UiButton>
      <UiButton size="small" variant="text" :disabled="busy" @click="$emit('edit')">查看 / 编辑</UiButton>
      <UiButton size="small" variant="text" :disabled="busy" @click="$emit('pin')">{{ entry.pinned ? '取消置顶' : '置顶' }}</UiButton>
      <UiButton size="small" variant="text" color="error" :disabled="busy" @click="$emit('remove')">删除</UiButton>
    </div>
  </article>
</template>
<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import { useClipboard } from '@/shared/composables/useClipboard'
import { formatDateTimeOr } from '@/shared/utils/datetime'
import type { PromptSnippet } from '@/types/prompt-library'
defineProps<{ entry: PromptSnippet; selected: boolean; busy: boolean }>()
defineEmits<{ select: [value: boolean]; share: []; edit: []; pin: []; remove: [] }>()
const { copyText } = useClipboard()
</script>
