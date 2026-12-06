<template>
  <details class="rounded-panel border border-border bg-card p-5" :open="!!profile?.content">
    <summary class="cursor-pointer font-semibold">
      提问画像
      <span class="ml-2 text-xs font-normal text-muted-foreground">{{ progress }}</span>
    </summary>
    <div class="mt-4 space-y-3">
      <HistoryMarkdown v-if="profile?.content" :text="profile.content" />
      <p v-else class="text-sm text-muted-foreground">累积 {{ FIRST_REPORTS }} 份报告后自动生成，此后每新增 {{ UPDATE_REPORTS }} 份更新。</p>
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
import HistoryMarkdown from '@/features/observability/components/local-history/HistoryMarkdown.vue'
import type { InsightProfile } from '@/types/insights'

const FIRST_REPORTS = 7
const UPDATE_REPORTS = 5

const props = defineProps<{ profile?: InsightProfile; disabled: boolean }>()
const emit = defineEmits<{ generate: [] }>()
const available = computed(() => props.profile?.availableReports || 0)
const generating = computed(() => props.profile?.status === 'pending' || props.profile?.status === 'running')
const progress = computed(() => {
  if (!props.profile?.content) return available.value >= FIRST_REPORTS ? `${available.value} 份报告` : `还差 ${FIRST_REPORTS - available.value} 份报告`
  const remaining = Math.max(0, UPDATE_REPORTS - (available.value - props.profile.reportCount))
  return remaining ? `基于 ${props.profile.reportCount} 份报告 · 再新增 ${remaining} 份自动更新` : `基于 ${props.profile.reportCount} 份报告`
})
</script>
