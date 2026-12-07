<template>
  <details class="rounded-panel border border-border bg-card p-5" :open="!!profile?.content">
    <summary class="cursor-pointer font-semibold">
      提问画像
      <span class="ml-2 text-xs font-normal text-muted-foreground">{{ progress }}</span>
    </summary>
    <div class="mt-4 space-y-3">
      <HistoryMarkdown v-if="profile?.content" :text="profile.content" />
      <p v-else class="text-sm text-muted-foreground">根据复盘报告整理你的提问习惯。</p>
      <p v-if="profile?.error" role="alert" class="text-sm text-destructive">{{ profile.error }}</p>
      <UiButton variant="outlined" :disabled="disabled || !available || generating" @click="emit('generate')">
        {{ generating ? '正在整理画像…' : '立即生成画像' }}
      </UiButton>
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
