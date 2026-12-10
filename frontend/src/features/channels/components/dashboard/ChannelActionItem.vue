<template>
  <UiListItem>
    <template #prepend><UiIcon size="small" :icon="icon" :color="iconColor" /></template>
    <span class="block" :class="{ 'font-medium': emphasized }">{{ label }}</span>
  </UiListItem>
</template>

<script setup lang="ts">
import UiIcon from '@/shared/ui/icon/Icon.vue'
import UiListItem from '@/shared/ui/navigation/ListItem.vue'

defineProps<{ icon: string; iconColor?: string; label: string; emphasized?: boolean }>()
</script>
