<template>
  <div
    role="tablist"
    class="ui-tabs flex flex-wrap gap-1 rounded-control border border-border bg-muted/35 p-1"
    @keydown="moveFocus($event, '[role=tab]', true)"
  >
    <slot></slot>
  </div>
</template>
<script setup lang="ts" generic="T">
import { moveFocus } from '@/shared/ui/navigation/moveFocus'
import { computed, provide } from 'vue'
import { toggleKey } from '@/shared/ui/button/context'
const props = defineProps<{ modelValue?: T }>()
const emit = defineEmits<{ 'update:modelValue': [value: T] }>()
provide(toggleKey, {
  value: computed(() => props.modelValue),
  disabled: computed(() => false),
  select: value => emit('update:modelValue', value as T)
})
</script>
