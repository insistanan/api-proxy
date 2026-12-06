<template>
  <details open class="absolute bottom-4 left-4 z-10 w-44 rounded-control border border-border bg-popover/95 p-3 text-xs shadow-sm">
    <summary class="cursor-pointer text-muted-foreground">正在生长</summary>
    <div v-for="item in items" :key="item.label" class="mt-3"><div class="mb-1 flex justify-between gap-2"><span>{{ item.label }}</span><span class="tabular-nums">{{ item.text }}</span></div><progress class="block h-1 w-full accent-primary" :value="item.value" :max="item.max" :aria-label="item.label"></progress></div>
  </details>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { ForestWorld } from '@/types/forest'
import { formatCompactNumber } from '@/shared/utils/format'
const props = defineProps<{ world: ForestWorld }>()
const items = computed(() => [
  { label: '灵感萌芽', value: props.world.seed, max: props.world.seedGoal, text: `${formatCompactNumber(props.world.seed)} / ${formatCompactNumber(props.world.seedGoal)}` },
  { label: '专注时光', value: props.world.focus, max: 3000000, text: `${Math.floor(props.world.focus / 60000)} / 50 分` },
  { label: '休息时光', value: props.world.rest, max: 600000, text: `${Math.floor(props.world.rest / 60000)} / 10 分` }
])
</script>
