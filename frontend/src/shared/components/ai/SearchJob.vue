<template>
  <div class="min-w-0 rounded-control bg-muted/60 px-3 py-2 text-sm">
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span role="status" class="min-w-0 flex-1 basis-40 font-medium [overflow-wrap:anywhere]">{{ job.stage }}</span>
      <span v-if="job.running && job.total" class="text-xs tabular-nums">
        {{ amount(job.current) }} / {{ amount(job.total) }} · {{ Math.floor((job.current * 100) / job.total) }}%
      </span>
      <UiButton v-if="job.running" size="small" variant="outlined" :disabled="busy" @click="emit('cancel', job.id)"
        >取消任务</UiButton
      >
    </div>
    <template v-if="job.running">
      <progress
        v-if="job.total"
        class="mt-1 block h-2 w-full accent-primary"
        :aria-label="job.stage"
        :max="job.total"
        :value="job.current"
      ></progress>
      <progress v-else class="mt-1 block h-2 w-full accent-primary" :aria-label="job.stage"></progress>
    </template>
    <p v-if="job.error" role="alert" class="mt-1 text-destructive [overflow-wrap:anywhere]">{{ job.error }}</p>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import type { SearchLibrary } from '@/shared/services/searchLibrary'
import { formatBytes } from '@/shared/utils/format'

const props = defineProps<{ job: SearchLibrary['job']; busy: boolean }>()
const emit = defineEmits<{ cancel: [id: string] }>()
const amount = (value: number) => (props.job.stage.startsWith('下载') ? formatBytes(value) : value)
</script>
