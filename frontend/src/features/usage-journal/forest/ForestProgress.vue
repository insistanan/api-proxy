<template>
  <div
    class="grid gap-4 border-t border-border bg-background px-4 py-4 sm:grid-cols-3 sm:gap-6"
    role="group"
    aria-label="正在生长"
  >
    <div v-for="item in items" :key="item.label" class="min-w-0 text-sm">
      <div class="mb-2 flex flex-wrap justify-between gap-x-2 gap-y-1">
        <span class="text-muted-foreground">{{ item.label }}</span
        ><span class="tabular-nums">{{ item.text }}</span>
      </div>
      <progress
        class="block h-1 w-full accent-primary"
        :value="item.value"
        :max="item.max"
        :aria-label="item.label"
        :aria-valuetext="item.text"
      ></progress>
    </div>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { ForestWorld } from '@/types/forest'
import { formatCompactNumber } from '@/shared/utils/format'
const props = defineProps<{ world: ForestWorld }>()
const items = computed(() => [
  {
    label: '用量积累',
    value: props.world.seed,
    max: props.world.seedGoal,
    text: `${formatCompactNumber(props.world.seed)} / ${formatCompactNumber(props.world.seedGoal)} Token`
  },
  {
    label: '专注时光',
    value: props.world.focus,
    max: 3000000,
    text: `${Math.floor(props.world.focus / 60000)} / 50 分`
  },
  { label: '休息时光', value: props.world.rest, max: 600000, text: `${Math.floor(props.world.rest / 60000)} / 10 分` }
])
</script>
