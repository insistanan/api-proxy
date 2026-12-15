<template>
  <span
    v-if="item"
    class="inline-flex items-center gap-1.5 rounded-badge px-2 py-1 text-xs font-medium"
    :class="item.tone"
  >
    <Icon :icon="item.icon" :size="14" />{{ item.title }}
  </span>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import Icon from '@/shared/ui/icon/Icon.vue'
import { statusFor } from '@/features/memo/status'
const props = defineProps<{ status: string }>()
const item = computed(() => statusFor(props.status))
</script>
