<template>
  <UiCard class="provider-editor-card">
    <div class="agent-config-panel-header">
      <h2 class="agent-config-panel-title min-w-0 break-all">{{ title }}</h2>
      <div class="agent-config-panel-actions">
        <slot name="actions"></slot>
        <UiButton
          color="error"
          variant="text"
          size="small"
          prepend-icon="mdi-delete"
          :disabled="removeDisabled"
          @click="emit('remove')"
          >删除提供商</UiButton
        >
      </div>
    </div>
    <hr class="border-0 border-t border-border" />
    <div class="p-4 p-5"><slot></slot></div>
    <slot name="footer"></slot>
  </UiCard>
</template>

<script setup lang="ts">
import UiButton from '@/shared/ui/button/Button.vue'
import UiCard from '@/shared/ui/card/Card.vue'

defineProps<{ title: string; removeDisabled?: boolean }>()
const emit = defineEmits<{ remove: [] }>()
</script>
