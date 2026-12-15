<template>
  <div :role="nav ? 'list' : undefined" class="ui-list space-y-1" @keydown="moveFocus($event, '.ui-list-item')">
    <slot></slot>
  </div>
</template>
<script setup lang="ts" generic="T">
import { moveFocus } from '@/shared/ui/navigation/moveFocus'
import { computed, provide } from 'vue'
import { listKey } from '@/shared/ui/navigation/context'
const props = defineProps<{ selected?: T[]; nav?: boolean }>()
const emit = defineEmits<{ 'update:selected': [value: T[]] }>()
provide(listKey, {
  selected: computed(() => props.selected ?? []),
  select: value => emit('update:selected', [value as T])
})
</script>
