<template>
  <article
    class="flex min-w-0 flex-col gap-3 rounded-panel border border-border bg-card p-4 transition-colors hover:border-primary/30"
  >
    <div v-if="entry.kind === 'todo'" class="flex flex-wrap items-start gap-2">
      <h3 v-if="entry.title" class="min-w-0 flex-1 break-words font-semibold">{{ entry.title }}</h3>
      <MemoStatusBadge :status="entry.status" />
    </div>
    <span v-if="entry.kind === 'todo' && entry.category" class="flex items-center gap-1.5 text-xs text-muted-foreground"
      ><Icon icon="mdi-tag" :size="14" />{{ entry.category }}</span
    >
    <p
      v-if="entry.content"
      class="whitespace-pre-wrap break-words text-sm leading-relaxed"
      :class="expanded ? '' : 'line-clamp-8'"
    >
      {{ entry.content }}
    </p>
    <button
      v-if="entry.content.length > 240 || entry.content.split('\n').length > 8"
      type="button"
      class="self-start text-xs text-primary hover:underline"
      :aria-expanded="expanded"
      @click="expanded = !expanded"
    >
      {{ expanded ? '收起内容' : '展开内容' }}
    </button>
    <div v-if="entry.attachments.length" class="space-y-3">
      <MemoAttachment
        v-for="attachment in entry.attachments"
        :key="attachment.id"
        :entry-id="entry.id"
        :attachment="attachment"
      />
    </div>
    <div class="flex flex-wrap items-center gap-1 border-t border-border pt-2">
      <time
        class="mr-auto text-xs text-muted-foreground"
        :datetime="new Date(entry.updatedAt).toISOString()"
        :title="`创建于 ${formatDateTime(entry.createdAt)}`"
        >{{ formatShortDateTime(entry.updatedAt) }}</time
      >
      <TooltipButton
        text="查看 / 编辑"
        icon="mdi-pencil"
        aria-label="查看或编辑卡片"
        :disabled="busy"
        @click="$emit('edit')"
      />
      <TooltipButton
        text="删除"
        icon="mdi-delete"
        color="error"
        aria-label="删除卡片"
        :disabled="busy"
        @click="$emit('remove')"
      />
    </div>
    <UiSelect
      v-if="entry.kind === 'todo'"
      :model-value="entry.status"
      label="更新状态"
      :items="memoStatuses"
      :disabled="busy"
      @update:model-value="$emit('status', $event as MemoStatus)"
    >
      <template #item="{ item }"><MemoStatusBadge :status="String(item.value)" /></template>
    </UiSelect>
  </article>
</template>
<script setup lang="ts">
import { ref } from 'vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import UiSelect from '@/shared/ui/select/Select.vue'
import TooltipButton from '@/shared/ui/button/TooltipButton.vue'
import { formatDateTime, formatShortDateTime } from '@/shared/utils/datetime'
import { memoStatuses } from '@/features/memo/status'
import MemoStatusBadge from '@/features/memo/components/MemoStatusBadge.vue'
import MemoAttachment from '@/features/memo/components/MemoAttachment.vue'
import type { MemoEntry, MemoStatus } from '@/types/memo'
defineProps<{ entry: MemoEntry; busy: boolean }>()
defineEmits<{ edit: []; remove: []; status: [value: MemoStatus] }>()
const expanded = ref(false)
</script>
