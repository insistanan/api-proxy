<template>
  <div class="setting-row">
    <div class="min-w-0">
      <div class="text-base font-medium"><slot name="title">{{ title }}</slot></div>
      <div v-if="$slots.description || description" class="text-sm text-muted-foreground" :class="descriptionClass">
        <slot name="description">{{ description }}</slot>
      </div>
    </div>
    <slot><UiSwitch v-model="enabled" :aria-label="switchLabel || title" /></slot>
  </div>
</template>

<script setup lang="ts">
import UiSwitch from '@/shared/ui/check/Switch.vue'

const enabled = defineModel<boolean>()
defineProps<{ title?: string; description?: string; descriptionClass?: string; switchLabel?: string }>()
</script>

<style scoped>
@reference "@/styles/index.css";
.setting-row { @apply flex items-center justify-between gap-6 min-h-18 py-4 border-b border-border/70; }
.setting-row.safety-master-row, .setting-row.ai-gate-head-row { @apply border-b-0; }
@media (max-width: 900px) {
  .setting-row { @apply items-start gap-5; }
}
</style>
