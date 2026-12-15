<template>
  <div class="setting-row" :class="{ 'setting-row--custom': $slots.default }">
    <div class="min-w-0">
      <div class="text-base font-medium">
        <slot name="title">{{ title }}</slot>
      </div>
      <div v-if="$slots.description || description" class="text-sm text-muted-foreground" :class="descriptionClass">
        <slot name="description">{{ description }}</slot>
      </div>
    </div>
    <slot
      ><UiSwitch
        v-model="enabled"
        :aria-label="switchLabel || title"
        :hint="description && !$slots.description ? description : undefined"
        class="setting-switch"
    /></slot>
  </div>
</template>

<script setup lang="ts">
import UiSwitch from '@/shared/ui/check/Switch.vue'

const enabled = defineModel<boolean>()
defineProps<{ title?: string; description?: string; descriptionClass?: string; switchLabel?: string }>()
</script>

<style scoped>
@reference "@/styles/index.css";
.setting-row {
  @apply grid grid-cols-[minmax(0,1fr)_auto] items-center gap-4 min-h-14 py-3 border-b border-border/70;
}
.setting-row--custom {
  grid-template-columns: minmax(9rem, 1fr) minmax(0, 2fr);
}
.setting-row--custom > :last-child {
  justify-self: end;
}
.setting-switch :deep(span[id]) {
  @apply sr-only;
}
.setting-row.safety-master-row,
.setting-row.ai-gate-head-row {
  @apply border-b-0;
}
@media (max-width: 900px) {
  .setting-row {
    @apply items-start gap-3;
  }
  .setting-row--custom {
    grid-template-columns: minmax(0, 1fr);
  }
  .setting-row--custom > :last-child {
    justify-self: start;
  }
}
</style>
