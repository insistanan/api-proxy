<template>
  <div class="min-w-0 space-y-3">
    <div role="search" :aria-label="label" class="flex min-w-0 flex-wrap items-end gap-2">
      <div class="min-w-0 basis-full sm:flex-[2_1_18rem]"><slot name="search"></slot></div>
      <slot name="filters"></slot>
      <UiButton size="small" variant="text" :disabled="!filtered" @click="$emit('reset')">重置筛选</UiButton>
      <slot name="actions"></slot>
    </div>
    <slot name="batch"></slot>
  </div>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'

defineProps<{ label: string; filtered: boolean }>()
defineEmits<{ reset: [] }>()
</script>
