<template>
  <div class="space-y-3" @keydown="moveFocus($event, 'summary')"><slot></slot></div>
</template>
<script setup lang="ts">
import { moveFocus } from '@/shared/ui/navigation/moveFocus'
import { provide, useId } from 'vue'
import { accordionKey } from '@/shared/ui/navigation/context'
const props = defineProps<{ multiple?: boolean; }>()
provide(accordionKey, props.multiple ? '' : useId())
</script>
