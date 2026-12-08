<template>
  <Tooltip :text="text" :location="location" :open-delay="150">
    <template #activator>
      <button
        type="button"
        :aria-label="label"
        class="inline-flex size-7 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-primary/10 hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
      >
        <Icon icon="mdi-alert-circle" :size="16" />
      </button>
    </template>
  </Tooltip>
</template>

<script setup lang="ts">
import Icon from '@/shared/ui/icon/Icon.vue'
import Tooltip from '@/shared/ui/overlay/Tooltip.vue'

withDefaults(defineProps<{ text: string; label?: string; location?: string }>(), {
  label: '查看说明',
  location: 'top'
})
</script>
