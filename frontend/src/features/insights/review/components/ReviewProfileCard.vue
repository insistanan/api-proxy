<template>
  <details class="rounded-panel border border-border bg-card p-3">
    <summary class="flex cursor-pointer flex-wrap items-center justify-between gap-2 font-semibold">
      <span>
        跨会话提问画像
        <span class="ml-2 text-xs font-normal text-muted-foreground">{{ progress }}</span>
      </span>
      <UiButton
        size="small"
        variant="outlined"
        :disabled="disabled || !available || generating"
        @click.stop.prevent="emit('generate')"
      >
        {{ generating ? '正在整理画像…' : profile?.content ? '重新生成画像' : '立即生成画像' }}
      </UiButton>
    </summary>
    <div class="mt-4 space-y-3">
      <p v-if="profile?.status === 'failed' && profile?.error" role="alert" class="text-sm text-destructive">
        {{ profile.error }}
      </p>
      <HistoryMarkdown v-if="profile?.content" :text="profile.content" />
      <p v-else class="text-sm text-muted-foreground">根据复盘报告整理你的提问习惯。</p>
    </div>
  </details>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import UiButton from '@/shared/ui/button/Button.vue'
import HistoryMarkdown from '@/shared/components/data/MarkdownContent.vue'
import type { InsightProfile } from '@/types/insights'

const props = defineProps<{ profile?: InsightProfile; disabled: boolean }>()
const emit = defineEmits<{ generate: [] }>()
const available = computed(() => props.profile?.availableReports || 0)
const generating = computed(() => props.profile?.status === 'pending' || props.profile?.status === 'running')
const progress = computed(() => {
  if (!props.profile?.content) return available.value ? `${available.value} 份报告` : '暂无报告'
  return `基于 ${props.profile.reportCount} 份报告`
})
</script>
