<template>
  <pre
    class="whitespace-pre-wrap font-sans text-sm leading-7 [overflow-wrap:anywhere]"
  ><template v-for="(piece, index) in pieces" :key="index"><mark v-if="piece.active" ref="target" class="rounded-sm bg-warning/35 px-0.5 font-semibold text-foreground outline-2 outline-warning" data-history-hit>{{ piece.text }}</mark><span v-else>{{ piece.text }}</span></template></pre>
</template>
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { revealHit } from '@/features/clients/history/historyReader'

const props = defineProps<{ text: string; offset: number; length: number }>()
const target = ref<HTMLElement[]>()
const pieces = computed(() => {
  const runes = [...props.text],
    start = Math.max(0, props.offset),
    end = Math.min(runes.length, start + props.length)
  return [
    { text: runes.slice(0, start).join(''), active: false },
    { text: runes.slice(start, end).join(''), active: true },
    { text: runes.slice(end).join(''), active: false }
  ]
})
async function reveal() {
  await nextTick()
  const hit = target.value?.[0]
  if (hit) revealHit(hit)
}
watch(() => [props.offset, props.length], reveal)
onMounted(reveal)
</script>
