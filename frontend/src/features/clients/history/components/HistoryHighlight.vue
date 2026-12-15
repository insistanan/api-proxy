<template>
  <pre
    class="whitespace-pre-wrap break-words font-sans text-sm leading-7"
  ><template v-for="(piece, index) in pieces" :key="index"><mark v-if="piece.active" ref="target" class="rounded-sm bg-warning/35 px-0.5 font-semibold text-foreground outline-2 outline-warning" data-history-hit>{{ piece.text }}</mark><span v-else>{{ piece.text }}</span></template></pre>
</template>
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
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
  target.value?.[0]?.scrollIntoView({ block: 'center', behavior: 'instant' })
}
watch(() => [props.text, props.offset, props.length], reveal)
onMounted(reveal)
</script>
