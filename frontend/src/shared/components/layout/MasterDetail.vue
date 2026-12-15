<template>
  <div class="master-detail" :class="{ 'show-detail': active && inspecting }">
    <div ref="list" tabindex="-1" class="master-list min-w-0">
      <slot name="list" :inspect="inspect"></slot>
    </div>
    <div ref="detail" tabindex="-1" class="master-content min-w-0">
      <button type="button" class="master-back mb-3 min-h-10 text-sm text-primary" @click="back">
        返回{{ label }}
      </button>
      <slot></slot>
    </div>
  </div>
</template>
<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
const props = defineProps<{ label: string; active: boolean }>()
const list = ref<HTMLElement>()
const detail = ref<HTMLElement>()
const inspecting = ref(props.active)
let origin: HTMLElement | null = null
function inspect() {
  origin = document.activeElement instanceof HTMLElement ? document.activeElement : null
  inspecting.value = true
}
watch(
  () => props.active && inspecting.value,
  visible => {
    if (visible && origin && !list.value?.getClientRects().length) detail.value?.focus()
  },
  { flush: 'post' }
)
async function back() {
  inspecting.value = false
  await nextTick()
  const target = origin?.isConnected && list.value?.contains(origin) ? origin : list.value
  target?.focus()
}
watch(
  () => props.active,
  active => {
    if (!active && inspecting.value) void back()
    else if (active) inspecting.value = true
  }
)
</script>
<style scoped>
.master-detail {
  display: grid;
  grid-template-columns: minmax(14rem, 17.5rem) minmax(0, 1fr);
  gap: var(--space-section);
  align-items: start;
}
.master-back {
  display: none;
}
@media (max-width: 1023px) {
  .master-detail {
    display: block;
  }
  .show-detail .master-list,
  .master-detail:not(.show-detail) .master-content {
    display: none;
  }
  .master-back {
    display: inline-flex;
    align-items: center;
  }
}
</style>
